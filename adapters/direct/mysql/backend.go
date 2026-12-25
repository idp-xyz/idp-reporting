// Package mysql reads a MySQL database (8.0 or later) for a direct source (adapters/direct, S31-D): with an account that can only read, in
// transactions that can only read, one bounded statement a read.
package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	my "github.com/go-sql-driver/mysql"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// Engine is the name of the database's kind in a connection's options.
const Engine = "mysql"

const (
	connectTimeout = 5 * time.Second
	// checkEvery is how long a found account is taken to be what it was: a grant that comes later is found within it.
	checkEvery = 5 * time.Minute
	// maxRelations bounds the listing of what a dataset may be made over.
	maxRelations = 2000
)

type backend struct {
	pool    *sql.DB
	name    string // the database that an operator's queries read when they name none
	schemas []string
	queries map[string]string
	timeout time.Duration

	mu      sync.Mutex
	checked time.Time
}

// Open makes the backend. Nothing is connected to yet. What MySQL calls a database is a schema of the options.
func Open(a direct.Access) (direct.Backend, error) {
	c := my.NewConfig()
	c.Net, c.Addr = "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port))
	c.User, c.Passwd = a.User, a.Password
	c.Timeout, c.ConnectionAttributes = connectTimeout, "program_name:idp-reporting"
	c.Logger = &my.NopLogger{} // the driver's own lines may name the host and the account
	c.TLS = a.TLS              // nil is plaintext, which the options allow on the loopback only
	if e := c.Apply(my.Charset("utf8mb4", "")); e != nil {
		return nil, fmt.Errorf("the connection cannot be made (its text is not shown): %w", r.ErrInvalid)
	}
	connector, e := my.NewConnector(c)
	if e != nil {
		return nil, fmt.Errorf("the connection cannot be made (its text is not shown): %w", r.ErrInvalid)
	}
	pool := sql.OpenDB(connector)
	pool.SetMaxOpenConns(a.MaxStatements)
	pool.SetMaxIdleConns(a.MaxStatements)
	pool.SetConnMaxIdleTime(5 * time.Minute)
	pool.SetConnMaxLifetime(time.Hour)
	return &backend{pool: pool, name: a.Database, schemas: slices.Clone(a.Schemas), queries: a.Queries, timeout: a.StatementTimeout}, nil
}

func (b *backend) Close() { _ = b.pool.Close() }

// session is what every read runs under, said anew each time, because a pooler in front of the database may hand on another's session.
// Instants are read in UTC, names are quoted with backticks, a backslash is a character, and a read sees one state of the database. The
// roles are all of the account's: what it could become is what it is judged by, and what it reads with. The database is entered after them
// and every time: a role may be all that opens it, and a connection keeps the rights it had when it entered.
func (b *backend) session() []string {
	return []string{
		fmt.Sprintf(`SET SESSION sql_mode = 'ONLY_FULL_GROUP_BY,STRICT_TRANS_TABLES,NO_BACKSLASH_ESCAPES,NO_ENGINE_SUBSTITUTION', time_zone = '+00:00', transaction_isolation = 'REPEATABLE-READ',
transaction_read_only = ON, max_execution_time = %d, lock_wait_timeout = %d, character_set_client = 'utf8mb4', character_set_connection = 'utf8mb4', character_set_results = 'utf8mb4'`,
			b.timeout.Milliseconds(), max(1, int(b.timeout/time.Second))),
		"SET ROLE ALL",
		"USE " + quote(b.name),
		"START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY",
	}
}

// reading runs f in a transaction that sees one state of the database and cannot change it, and answers the time it began. A connection on
// which anything failed is not used again.
func (b *backend) reading(ctx context.Context, f func(*sql.Conn) error) (at time.Time, err error) {
	conn, e := b.pool.Conn(ctx)
	if e != nil {
		return at, unavailable(ctx, e)
	}
	defer func() {
		if err == nil {
			done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_, e := conn.ExecContext(done, "ROLLBACK")
			if e == nil {
				_ = conn.Close()
				return
			}
		}
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	for _, text := range b.session() {
		if _, e = conn.ExecContext(ctx, text); e != nil {
			return at, translate(ctx, e)
		}
	}
	var began string
	if e = conn.QueryRowContext(ctx, "SELECT DATE_FORMAT(UTC_TIMESTAMP(6), "+inFull+")").Scan(&began); e != nil {
		return at, translate(ctx, e)
	}
	if at, e = time.Parse("2006-01-02T15:04:05.000000", began); e != nil {
		return at, fmt.Errorf("the database's clock cannot be read: %w", r.ErrUnavailable)
	}
	return at, f(conn)
}

// unavailable is a database that cannot be asked. The driver's text stays here: it can name the host and the account.
func unavailable(ctx context.Context, e error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var known *my.MySQLError
	if errors.As(e, &known) {
		return fmt.Errorf("the database refused the connection (error %d): %w", known.Number, r.ErrUnavailable)
	}
	return fmt.Errorf("the database cannot be reached: %w", r.ErrUnavailable)
}

// The server's errors that its SQLSTATE does not tell apart.
var kinds = map[uint16]error{
	3024: direct.ErrTooSlow, 1205: direct.ErrTooSlow, 1317: direct.ErrTooSlow, 1969: direct.ErrTooSlow, // out of its time, waited for a lock, interrupted
	1356: direct.ErrRelation, 1449: direct.ErrRelation, 1792: direct.ErrRelation, // a view over what is gone, a definer that is gone, a write
	1690: direct.ErrStatement, 1411: direct.ErrStatement, 1242: direct.ErrStatement, // out of range, a text that is no date, more than one row
}

// translate is a failed statement as the engine tells the causes apart. Of the server's answer only the number is kept: its message can hold a
// value of the data.
func translate(ctx context.Context, e error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var known *my.MySQLError
	if !errors.As(e, &known) {
		return unavailable(ctx, e)
	}
	kind, state := kinds[known.Number], string(known.SQLState[:])
	switch {
	case kind != nil:
	case strings.HasPrefix(state, "42"):
		kind = direct.ErrRelation
	case strings.HasPrefix(state, "22"), strings.HasPrefix(state, "45"):
		kind = direct.ErrStatement
	default:
		kind = r.ErrUnavailable
	}
	return fmt.Errorf("error %d: %w", known.Number, kind)
}

// Check implements direct.Backend.
func (b *backend) Check(ctx context.Context) error {
	_, e := b.reading(ctx, func(conn *sql.Conn) error { return b.account(ctx, conn) })
	return e
}

// account reads the grants of the account and of its roles, and holds them to reading.
func (b *backend) account(ctx context.Context, conn *sql.Conn) error {
	why := ""
	if e := each(ctx, conn, "SHOW GRANTS", nil, func(v []sql.RawBytes) error {
		if more := beyondReading(string(v[0])); more != "" && why == "" {
			why = "the account has " + more
		}
		return nil
	}); e != nil {
		return e
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if why != "" {
		b.checked = time.Time{}
		return &direct.AccountError{Why: why}
	}
	b.checked = time.Now()
	return nil
}

// readOnly holds the account to its rule before anything of the source is read, unless it was found so a short while ago.
func (b *backend) readOnly(ctx context.Context, conn *sql.Conn) error {
	b.mu.Lock()
	fresh := !b.checked.IsZero() && time.Since(b.checked) < checkEvery
	b.mu.Unlock()
	if fresh {
		return nil
	}
	return b.account(ctx, conn)
}

// each runs a query and gives f every row, whose values are only good until it returns. When f stops, the connection is given up rather than
// read to the end of what the server still sends.
func each(ctx context.Context, conn *sql.Conn, text string, args []any, f func([]sql.RawBytes) error) error {
	asked, stop := context.WithCancel(ctx)
	defer stop()
	rows, e := conn.QueryContext(asked, text, args...)
	if e != nil {
		return translate(ctx, e)
	}
	defer rows.Close()
	names, e := rows.Columns()
	if e != nil {
		return translate(ctx, e)
	}
	values, into := make([]sql.RawBytes, len(names)), make([]any, len(names))
	for i := range values {
		into[i] = &values[i]
	}
	for rows.Next() {
		if e = rows.Scan(into...); e != nil {
			return translate(ctx, e)
		}
		if e = f(values); e != nil {
			stop()
			return e
		}
	}
	if e = rows.Err(); e != nil {
		return translate(ctx, e)
	}
	return nil
}

var families = map[string]direct.Family{
	"char": direct.FamilyString, "varchar": direct.FamilyString, "tinytext": direct.FamilyString, "text": direct.FamilyString, "mediumtext": direct.FamilyString, "longtext": direct.FamilyString,
	"enum": direct.FamilyString, "set": direct.FamilyString,
	"tinyint": direct.FamilyInteger, "smallint": direct.FamilyInteger, "mediumint": direct.FamilyInteger, "int": direct.FamilyInteger, "bigint": direct.FamilyInteger, "year": direct.FamilyInteger,
	"decimal": direct.FamilyDecimal, "date": direct.FamilyDate, "datetime": direct.FamilyTime, "timestamp": direct.FamilyInstant,
}

// family is what a column holds, by its type's name and, of a table or view, its whole type. MySQL has no boolean: tinyint(1), which BOOLEAN
// makes, and bit(1) are taken for one, and a value that is neither 0 nor 1 does not fit.
func family(name, whole string) direct.Family {
	if whole == "tinyint(1)" || whole == "bit(1)" {
		return direct.FamilyBoolean
	}
	if f, ok := families[name]; ok {
		return f
	}
	return direct.FamilyOther
}

const columnsSQL = `SELECT TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, DATA_TYPE, COLUMN_TYPE, IS_NULLABLE = 'YES', COLUMN_COMMENT, COALESCE(CHARACTER_SET_NAME, ''), COALESCE(COLLATION_NAME, '')
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND FIND_IN_SET('select', PRIVILEGES) > 0 ORDER BY ORDINAL_POSITION`

// describe is the relation's columns as the transaction sees them; with names, those, and direct.MissingColumns when one is not there.
func (b *backend) describe(ctx context.Context, conn *sql.Conn, rel direct.Relation, names []string) ([]column, error) {
	var all []column
	if rel.Query != "" {
		text, ok := b.queries[rel.Query]
		if !ok {
			return nil, direct.ErrRelation
		}
		found, e := describeQuery(ctx, conn, "SELECT * FROM "+from(rel, map[string]string{rel.Query: text})+" LIMIT 0")
		if e != nil {
			return nil, e
		}
		all = found
	} else {
		if !slices.Contains(b.schemas, rel.Schema) {
			return nil, direct.ErrRelation
		}
		if e := each(ctx, conn, columnsSQL, []any{rel.Schema, rel.Name}, func(v []sql.RawBytes) error {
			// The server may compare names without their case; a definition names a relation exactly.
			if string(v[0]) != rel.Schema || string(v[1]) != rel.Name {
				return nil
			}
			name, whole := strings.ToLower(string(v[3])), strings.ToLower(string(v[4]))
			c := column{charset: string(v[7]), collation: string(v[8])}
			c.Name, c.Type, c.Family, c.Nullable, c.Comment = string(v[2]), whole, family(name, whole), string(v[5]) == "1", string(v[6])
			if name == "enum" || name == "set" {
				c.Type = name // the whole type lists every value
			}
			all = append(all, c)
			return nil
		}); e != nil {
			return nil, e
		}
		if len(all) == 0 {
			return nil, direct.ErrRelation
		}
	}
	if names == nil {
		return all, nil
	}
	var gone []string
	for _, n := range names {
		if !slices.ContainsFunc(all, func(c column) bool { return c.Name == n }) {
			gone = append(gone, n)
		}
	}
	if len(gone) > 0 {
		return nil, direct.MissingColumns(gone)
	}
	return slices.DeleteFunc(all, func(c column) bool { return !slices.Contains(names, c.Name) }), nil
}

// describeQuery is the columns of an operator's query, as the driver knows them: whether a number is a tinyint(1) is not said.
func describeQuery(ctx context.Context, conn *sql.Conn, text string) ([]column, error) {
	rows, e := conn.QueryContext(ctx, text)
	if e != nil {
		return nil, translate(ctx, e)
	}
	defer rows.Close()
	types, e := rows.ColumnTypes()
	if e != nil {
		return nil, translate(ctx, e)
	}
	var out []column
	for _, t := range types {
		name := strings.ToLower(t.DatabaseTypeName())
		out = append(out, column{SourceColumn: direct.SourceColumn{Name: t.Name(), Type: name, Family: family(strings.TrimPrefix(name, "unsigned "), ""), Nullable: true}})
	}
	if rows.Next(); rows.Err() != nil {
		return nil, translate(ctx, rows.Err())
	}
	return out, nil
}

// Describe implements direct.Backend.
func (b *backend) Describe(ctx context.Context, rel direct.Relation, names []string) ([]direct.SourceColumn, error) {
	var out []direct.SourceColumn
	_, e := b.reading(ctx, func(conn *sql.Conn) error {
		if e := b.readOnly(ctx, conn); e != nil {
			return e
		}
		found, e := b.describe(ctx, conn, rel, names)
		for _, c := range found {
			out = append(out, c.SourceColumn)
		}
		return e
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// Of a view the server's comment is the word VIEW, or what is wrong with it.
const relationsSQL = `SELECT t.TABLE_SCHEMA, t.TABLE_NAME, IF(t.TABLE_TYPE = 'VIEW', 'view', 'table'), IF(t.TABLE_TYPE = 'VIEW', '', t.TABLE_COMMENT) FROM information_schema.TABLES t
WHERE t.TABLE_SCHEMA = ? AND t.TABLE_TYPE IN ('BASE TABLE', 'VIEW') AND EXISTS (SELECT 1 FROM information_schema.COLUMNS c
WHERE c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME AND FIND_IN_SET('select', c.PRIVILEGES) > 0) ORDER BY t.TABLE_NAME LIMIT ` // maxRelations

// Relations implements direct.Backend.
func (b *backend) Relations(ctx context.Context) ([]direct.SourceRelation, error) {
	out := []direct.SourceRelation{}
	for name := range b.queries {
		out = append(out, direct.SourceRelation{Relation: direct.Relation{Query: name}, Kind: "query"})
	}
	slices.SortFunc(out, func(x, y direct.SourceRelation) int { return strings.Compare(x.Query, y.Query) })
	own := len(out)
	_, e := b.reading(ctx, func(conn *sql.Conn) error {
		if e := b.readOnly(ctx, conn); e != nil {
			return e
		}
		for _, schema := range slices.Sorted(slices.Values(b.schemas)) {
			if e := each(ctx, conn, relationsSQL+strconv.Itoa(maxRelations-(len(out)-own)), []any{schema}, func(v []sql.RawBytes) error {
				if string(v[0]) == schema {
					out = append(out, direct.SourceRelation{Relation: direct.Relation{Schema: schema, Name: string(v[1])}, Kind: string(v[2]), Comment: string(v[3])})
				}
				return nil
			}); e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

// Read implements direct.Backend: the account, the relation and the rows are looked at in one transaction, so that what is read is what was
// checked.
func (b *backend) Read(ctx context.Context, p direct.Plan) (direct.Rows, error) {
	var out direct.Rows
	zone, e := time.LoadLocation(p.Definition.Timezone)
	if e != nil {
		return out, fmt.Errorf("the definition's timezone: %w", r.ErrInvalid)
	}
	at, e := b.reading(ctx, func(conn *sql.Conn) error {
		if e := b.readOnly(ctx, conn); e != nil {
			return e
		}
		found, e := b.describe(ctx, conn, p.Definition.Relation, p.Definition.Sources())
		if e != nil {
			return e
		}
		columns, described := map[string]column{}, []direct.SourceColumn{}
		for _, c := range found {
			columns[c.Name] = c
			described = append(described, c.SourceColumn)
		}
		if problems := direct.FitTypes(p.Definition, described); len(problems) > 0 {
			return &direct.ColumnError{Problem: problems[0], Err: direct.ErrRelation}
		}
		text, args, e := build(p, columns, b.queries, zone)
		if e != nil {
			return e
		}
		if out, e = collect(ctx, conn, p, columns, zone, text, args); e != nil {
			return e
		}
		return damaged(ctx, conn)
	})
	if e != nil {
		return direct.Rows{}, e
	}
	out.At = at.UTC()
	return out, nil
}

// The warnings with which MySQL answers a value that it made up: a text cut by GROUP_CONCAT, a number out of its range, a text that is no
// number or no date taken for 0 or for nothing, a result too long to be sent. PostgreSQL fails such a statement, and so does this.
var madeUp = map[string]bool{"1260": true, "1264": true, "1265": true, "1292": true, "1301": true, "1366": true, "1406": true, "1411": true, "1690": true}

func damaged(ctx context.Context, conn *sql.Conn) error {
	found := ""
	if e := each(ctx, conn, "SHOW WARNINGS", nil, func(v []sql.RawBytes) error {
		if code := string(v[1]); found == "" && madeUp[code] {
			found = code
		}
		return nil
	}); e != nil {
		return e
	}
	if found != "" {
		return fmt.Errorf("warning %s: %w", found, direct.ErrStatement)
	}
	return nil
}

// collect takes the rows of the statement apart as build put them together.
func collect(ctx context.Context, conn *sql.Conn, p direct.Plan, columns map[string]column, zone *time.Location, text string, args []any) (direct.Rows, error) {
	d := p.Definition
	out, n, size := direct.Rows{Rows: [][]*string{}}, len(d.Columns), 0
	var summed []string
	for _, c := range d.Columns {
		if c.Fold == direct.FoldSum {
			summed = append(summed, c.ID)
		}
	}
	e := each(ctx, conn, text, args, func(raw []sql.RawBytes) error {
		values := make([]*string, len(raw))
		for i, b := range raw {
			if b == nil {
				continue
			}
			v := string(b)
			if i < n && d.Columns[i].Type == "datetime" {
				v = instant(v, columns[d.Columns[i].Source], d.Columns[i].Clock, zone)
			}
			values[i], size = &v, size+len(v)
		}
		if size > r.MaxResultBytes {
			return direct.ErrTooLarge
		}
		out.Rows = append(out.Rows, values[:n:n])
		if d.Grouped {
			for i, id := range summed {
				if v := values[n+i]; out.Misfit == "" && (v == nil || *v != "f") {
					out.Misfit = id
				}
			}
		} else if d.Scope != "" {
			out.Scopes = append(out.Scopes, values[n])
		}
		return nil
	})
	if e != nil {
		return direct.Rows{}, e
	}
	return out, nil
}

// instant is the raw form of a time that was read as a clock shows it. What is no time (MySQL can hold the day 0000-00-00) stays as it is,
// and fits nothing.
func instant(text string, c column, clock string, zone *time.Location) string {
	if c.Family == direct.FamilyInstant || clock == direct.ClockUTC {
		return text + "Z"
	}
	wall, e := time.Parse("2006-01-02T15:04:05", text)
	if e != nil {
		return text
	}
	return direct.OnClock(wall, zone).UTC().Format("2006-01-02T15:04:05.000000") + "Z"
}
