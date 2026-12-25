// Package pgsql reads a PostgreSQL database for a direct source (adapters/direct, S31-A): with an account that can only read, in
// transactions that can only read, one bounded statement a read.
package pgsql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"idp.local/reporting/adapters/direct"
	r "idp.local/reporting/reporting"
)

// Engine is the name of the database's kind in a connection's options.
const Engine = "postgresql"

const (
	connectTimeout = 5 * time.Second
	// checkEvery is how long a found account is taken to be what it was: a grant that comes later is found within it.
	checkEvery = 5 * time.Minute
	// maxRelations bounds the listing of what a dataset may be made over.
	maxRelations = 2000
)

type backend struct {
	pool    *pgxpool.Pool
	schemas []string
	queries map[string]string
	timeout time.Duration

	mu      sync.Mutex
	checked time.Time
}

// Open makes the backend. Nothing is connected to yet. Nothing of the server's environment (PGHOST, PGOPTIONS, a password file) takes part.
func Open(a direct.Access) (direct.Backend, error) {
	c, e := pgxpool.ParseConfig("host=localhost port=5432 user=x password=x dbname=x sslmode=disable")
	if e != nil {
		return nil, fmt.Errorf("the environment makes no connection possible (its text is not shown): %w", r.ErrInvalid)
	}
	conn := c.ConnConfig
	conn.Host, conn.Port, conn.Database, conn.User, conn.Password = a.Host, uint16(a.Port), a.Database, a.User, a.Password
	conn.TLSConfig, conn.Fallbacks, conn.ValidateConnect, conn.AfterConnect = a.TLS, nil, nil, nil
	conn.RuntimeParams = map[string]string{"application_name": "idp-reporting"}
	conn.ConnectTimeout = connectTimeout
	// Unnamed statements only, so that a connection pooler in front of the database sees nothing that outlives a transaction. Every parameter
	// is a text or a list of texts, cast where it stands.
	conn.DefaultQueryExecMode = pgx.QueryExecModeExec
	c.MaxConns, c.MinConns, c.MaxConnIdleTime, c.MaxConnLifetime = int32(a.MaxStatements), 0, 5*time.Minute, time.Hour
	pool, e := pgxpool.NewWithConfig(context.Background(), c)
	if e != nil {
		return nil, fmt.Errorf("the connection cannot be made (its text is not shown): %w", r.ErrInvalid)
	}
	return &backend{pool: pool, schemas: slices.Clone(a.Schemas), queries: a.Queries, timeout: a.StatementTimeout}, nil
}

func (b *backend) Close() { b.pool.Close() }

// session sets what every statement of the transaction runs under. The names of pg_catalog come first, so that no function or operator of
// a schema stands in for the database's own; the allowed schemas follow because the functions a view calls may count on them.
const session = `SELECT set_config('statement_timeout', $1::text, true), set_config('lock_timeout', $1::text, true), set_config('idle_in_transaction_session_timeout', '60000', true),
set_config('TimeZone', 'UTC', true), set_config('DateStyle', 'ISO, YMD', true), set_config('client_encoding', 'UTF8', true), set_config('search_path', $2::text, true), transaction_timestamp()`

// reading runs f in a transaction that sees one state of the database and cannot change it, and answers the time it began.
func (b *backend) reading(ctx context.Context, f func(pgx.Tx) error) (time.Time, error) {
	var at time.Time
	tx, e := b.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if e != nil {
		return at, unavailable(ctx, e)
	}
	defer func() {
		done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(done)
	}()
	path := []string{"pg_catalog"}
	for _, s := range b.schemas {
		path = append(path, quote(s))
	}
	discard := make([]*string, 7)
	into := []any{}
	for i := range discard {
		into = append(into, &discard[i])
	}
	if e = tx.QueryRow(ctx, session, strconv.FormatInt(b.timeout.Milliseconds(), 10), strings.Join(append(path, "pg_temp"), ", ")).Scan(append(into, &at)...); e != nil {
		return at, translate(ctx, e)
	}
	return at, f(tx)
}

// unavailable is a database that cannot be asked. The driver's text stays here: it can name the host and the account.
func unavailable(ctx context.Context, e error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var pg *pgconn.PgError
	if errors.As(e, &pg) {
		return fmt.Errorf("the database refused the connection (SQLSTATE %s): %w", pg.Code, r.ErrUnavailable)
	}
	return fmt.Errorf("the database cannot be reached: %w", r.ErrUnavailable)
}

// translate is a failed statement as the engine tells the causes apart. Of the database's answer only the SQLSTATE is kept: its message can
// hold a value of the data.
func translate(ctx context.Context, e error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var pg *pgconn.PgError
	if !errors.As(e, &pg) {
		return unavailable(ctx, e)
	}
	kind := r.ErrUnavailable
	switch {
	case pg.Code == "57014", pg.Code == "55P03":
		kind = direct.ErrTooSlow
	case strings.HasPrefix(pg.Code, "42"), strings.HasPrefix(pg.Code, "3F"), pg.Code == "25006", pg.Code == "0A000":
		kind = direct.ErrRelation
	case strings.HasPrefix(pg.Code, "22"), strings.HasPrefix(pg.Code, "P0"), strings.HasPrefix(pg.Code, "23"):
		kind = direct.ErrStatement
	}
	return fmt.Errorf("SQLSTATE %s: %w", pg.Code, kind)
}

// Check implements direct.Backend.
func (b *backend) Check(ctx context.Context) error {
	_, e := b.reading(ctx, func(tx pgx.Tx) error { return b.account(ctx, tx) })
	return e
}

// accountSQL answers the first thing the account can do besides reading, and null when there is none. A role the account is a member of
// counts as the account, inherited or not, because it could become it. Relations of the database's own schemas do not count: everyone may
// write some of them (pg_settings), and it changes nothing there.
const accountSQL = `WITH member AS (SELECT oid, rolname, rolsuper, rolcreaterole, rolcreatedb, rolreplication FROM pg_catalog.pg_roles WHERE pg_catalog.pg_has_role(current_user, oid, 'MEMBER')),
relation AS (SELECT c.oid, n.nspname, c.relname, c.relowner FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r','p','v','m','f') AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_')
SELECT coalesce(
 (SELECT 'the account is a superuser' FROM pg_catalog.pg_roles WHERE rolname = current_user AND rolsuper),
 (SELECT 'the account is, or can become, ' || CASE WHEN rolsuper THEN 'a superuser' WHEN rolcreaterole THEN 'a role that makes roles' WHEN rolcreatedb THEN 'a role that makes databases' ELSE 'a replication role' END
  FROM member WHERE rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication LIMIT 1),
 (SELECT 'the account is a member of ' || rolname FROM member WHERE rolname IN ('pg_write_all_data','pg_write_server_files','pg_execute_server_program') ORDER BY rolname LIMIT 1),
 (SELECT 'the account owns ' || quote_ident(nspname) || '.' || quote_ident(relname) FROM relation JOIN member ON member.oid = relowner ORDER BY nspname, relname LIMIT 1),
 (SELECT 'the account can write ' || quote_ident(nspname) || '.' || quote_ident(relname) FROM relation CROSS JOIN member
  WHERE pg_catalog.has_table_privilege(member.oid, relation.oid, 'INSERT, UPDATE, DELETE, TRUNCATE') OR pg_catalog.has_any_column_privilege(member.oid, relation.oid, 'INSERT, UPDATE')
  ORDER BY nspname, relname LIMIT 1))`

func (b *backend) account(ctx context.Context, tx pgx.Tx) error {
	var why *string
	if e := tx.QueryRow(ctx, accountSQL).Scan(&why); e != nil {
		return translate(ctx, e)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if why != nil {
		b.checked = time.Time{}
		return &direct.AccountError{Why: *why}
	}
	b.checked = time.Now()
	return nil
}

// readOnly holds the account to its rule before anything of the source is read, unless it was found so a short while ago.
func (b *backend) readOnly(ctx context.Context, tx pgx.Tx) error {
	b.mu.Lock()
	fresh := !b.checked.IsZero() && time.Since(b.checked) < checkEvery
	b.mu.Unlock()
	if fresh {
		return nil
	}
	return b.account(ctx, tx)
}

// relationSQL is the relation's oid, when the account may read a column of it.
const relationSQL = `SELECT c.oid::int8 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1::text AND c.relname = $2::text AND c.relkind IN ('r','p','v','m','f') AND pg_catalog.has_schema_privilege(n.oid, 'USAGE') AND pg_catalog.has_any_column_privilege(c.oid, 'SELECT')`

// columnsSQL is the relation's readable columns.
const columnsSQL = `SELECT a.attname::text, a.atttypid::int8, pg_catalog.format_type(a.atttypid, a.atttypmod), NOT a.attnotnull, coalesce(pg_catalog.col_description(a.attrelid, a.attnum), '')
FROM pg_catalog.pg_attribute a WHERE a.attrelid = $1::text::int8::oid AND a.attnum > 0 AND NOT a.attisdropped AND pg_catalog.has_column_privilege(a.attrelid, a.attnum, 'SELECT') ORDER BY a.attnum`

// typesSQL follows each type to the one it is made of: a domain holds what its base type holds.
const typesSQL = `WITH RECURSIVE base AS (SELECT t.oid AS asked, t.oid, t.typname, t.typtype, t.typbasetype, t.typnamespace FROM pg_catalog.pg_type t WHERE t.oid::int8 = ANY($1::text[]::int8[])
UNION ALL SELECT b.asked, t.oid, t.typname, t.typtype, t.typbasetype, t.typnamespace FROM base b JOIN pg_catalog.pg_type t ON t.oid = b.typbasetype WHERE b.typtype = 'd')
SELECT asked::int8, typname::text, typtype = 'e', typnamespace = 'pg_catalog'::regnamespace, pg_catalog.format_type(asked, NULL) FROM base WHERE typtype <> 'd'`

var families = map[string]direct.Family{
	"text": direct.FamilyString, "varchar": direct.FamilyString, "bpchar": direct.FamilyString, "name": direct.FamilyString, "uuid": direct.FamilyString,
	"int2": direct.FamilyInteger, "int4": direct.FamilyInteger, "int8": direct.FamilyInteger, "numeric": direct.FamilyDecimal,
	"date": direct.FamilyDate, "timestamp": direct.FamilyTime, "timestamptz": direct.FamilyInstant, "bool": direct.FamilyBoolean,
}

// describe is the relation's columns as the transaction sees them; with names, those, and direct.MissingColumns when one is not there.
func (b *backend) describe(ctx context.Context, tx pgx.Tx, rel direct.Relation, names []string) ([]column, error) {
	type found struct {
		column
		oid int64
	}
	var all []found
	if rel.Query != "" {
		text, ok := b.queries[rel.Query]
		if !ok {
			return nil, direct.ErrRelation
		}
		d, e := tx.Conn().PgConn().Prepare(ctx, "", "SELECT * FROM "+from(rel, map[string]string{rel.Query: text}), nil)
		if e != nil {
			return nil, translate(ctx, e)
		}
		for _, f := range d.Fields {
			all = append(all, found{column{SourceColumn: direct.SourceColumn{Name: f.Name, Nullable: true}}, int64(f.DataTypeOID)})
		}
	} else {
		if !slices.Contains(b.schemas, rel.Schema) {
			return nil, direct.ErrRelation
		}
		var oid int64
		if e := tx.QueryRow(ctx, relationSQL, rel.Schema, rel.Name).Scan(&oid); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				return nil, direct.ErrRelation
			}
			return nil, translate(ctx, e)
		}
		rows, e := tx.Query(ctx, columnsSQL, strconv.FormatInt(oid, 10))
		if e != nil {
			return nil, translate(ctx, e)
		}
		for rows.Next() {
			var c found
			if e = rows.Scan(&c.Name, &c.oid, &c.Type, &c.Nullable, &c.Comment); e != nil {
				rows.Close()
				return nil, translate(ctx, e)
			}
			all = append(all, c)
		}
		if e = rows.Err(); e != nil {
			return nil, translate(ctx, e)
		}
	}
	if names != nil {
		var gone []string
		for _, n := range names {
			if !slices.ContainsFunc(all, func(c found) bool { return c.Name == n }) {
				gone = append(gone, n)
			}
		}
		if len(gone) > 0 {
			return nil, direct.MissingColumns(gone)
		}
		all = slices.DeleteFunc(all, func(c found) bool { return !slices.Contains(names, c.Name) })
	}
	var oids []string
	for _, c := range all {
		oids = append(oids, strconv.FormatInt(c.oid, 10))
	}
	rows, e := tx.Query(ctx, typesSQL, oids)
	if e != nil {
		return nil, translate(ctx, e)
	}
	type kind struct {
		base, name string
		family     direct.Family
	}
	kinds := map[int64]kind{}
	for rows.Next() {
		var oid int64
		var k kind
		var enum, own bool
		if e = rows.Scan(&oid, &k.base, &enum, &own, &k.name); e != nil {
			rows.Close()
			return nil, translate(ctx, e)
		}
		k.family = direct.FamilyOther
		if f, ok := families[k.base]; ok && own {
			k.family = f
		} else if enum {
			k.family = direct.FamilyString
		}
		if !own {
			k.base = "" // another schema's type of a known name is not that type
		}
		kinds[oid] = k
	}
	if e = rows.Err(); e != nil {
		return nil, translate(ctx, e)
	}
	out := make([]column, 0, len(all))
	for _, c := range all {
		k, ok := kinds[c.oid]
		if !ok {
			k.family = direct.FamilyOther
		}
		c.Family, c.base = k.family, k.base
		if c.Type == "" {
			c.Type = k.name
		}
		out = append(out, c.column)
	}
	return out, nil
}

// Describe implements direct.Backend.
func (b *backend) Describe(ctx context.Context, rel direct.Relation, names []string) ([]direct.SourceColumn, error) {
	var out []direct.SourceColumn
	_, e := b.reading(ctx, func(tx pgx.Tx) error {
		if e := b.readOnly(ctx, tx); e != nil {
			return e
		}
		found, e := b.describe(ctx, tx, rel, names)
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

const relationsSQL = `SELECT n.nspname::text, c.relname::text, CASE WHEN c.relkind IN ('v','m') THEN 'view' ELSE 'table' END, coalesce(pg_catalog.obj_description(c.oid, 'pg_class'), '')
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = ANY($1::text[]) AND c.relkind IN ('r','p','v','m','f') AND NOT c.relispartition AND pg_catalog.has_schema_privilege(n.oid, 'USAGE') AND pg_catalog.has_any_column_privilege(c.oid, 'SELECT')
ORDER BY n.nspname, c.relname LIMIT $2::text::int`

// Relations implements direct.Backend.
func (b *backend) Relations(ctx context.Context) ([]direct.SourceRelation, error) {
	out := []direct.SourceRelation{}
	for name := range b.queries {
		out = append(out, direct.SourceRelation{Relation: direct.Relation{Query: name}, Kind: "query"})
	}
	slices.SortFunc(out, func(x, y direct.SourceRelation) int { return strings.Compare(x.Query, y.Query) })
	_, e := b.reading(ctx, func(tx pgx.Tx) error {
		if e := b.readOnly(ctx, tx); e != nil {
			return e
		}
		rows, e := tx.Query(ctx, relationsSQL, b.schemas, strconv.Itoa(maxRelations))
		if e != nil {
			return translate(ctx, e)
		}
		defer rows.Close()
		for rows.Next() {
			var v direct.SourceRelation
			if e = rows.Scan(&v.Schema, &v.Name, &v.Kind, &v.Comment); e != nil {
				return translate(ctx, e)
			}
			out = append(out, v)
		}
		if e = rows.Err(); e != nil {
			return translate(ctx, e)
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
	at, e := b.reading(ctx, func(tx pgx.Tx) error {
		if e := b.readOnly(ctx, tx); e != nil {
			return e
		}
		found, e := b.describe(ctx, tx, p.Definition.Relation, p.Definition.Sources())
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
		text, args, e := build(p, columns, b.queries)
		if e != nil {
			return e
		}
		rows, e := tx.Query(ctx, text, args...)
		if e != nil {
			return translate(ctx, e)
		}
		defer rows.Close()
		out, e = collect(p, rows)
		if e != nil {
			return e
		}
		if e = rows.Err(); e != nil {
			return translate(ctx, e)
		}
		return nil
	})
	if e != nil {
		return direct.Rows{}, e
	}
	out.At = at.UTC()
	return out, nil
}

// collect takes the rows of the statement apart as build put them together.
func collect(p direct.Plan, rows pgx.Rows) (direct.Rows, error) {
	d := p.Definition
	out, n, size := direct.Rows{Rows: [][]*string{}}, len(d.Columns), 0
	var summed []string
	for _, c := range d.Columns {
		if c.Fold == direct.FoldSum {
			summed = append(summed, c.ID)
		}
	}
	for rows.Next() {
		raw := rows.RawValues()
		values := make([]*string, len(raw))
		for i, b := range raw {
			if b != nil {
				v := string(b)
				values[i] = &v
				size += len(v)
			}
		}
		if size > r.MaxResultBytes {
			return direct.Rows{}, direct.ErrTooLarge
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
	}
	return out, nil
}
