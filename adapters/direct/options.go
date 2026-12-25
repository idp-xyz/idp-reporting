package direct

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	r "idp.local/reporting/reporting"
)

// Options is a connection's `options` object (docs/DEPLOYMENT.md, "Connecting a database directly"). No field holds a secret: AuthEnv names
// the environment variable that holds the account's password.
type Options struct {
	// Engine is the database's kind, `postgresql` or `mysql`, `api` for requests over HTTP, or `files` for tables people keep in the platform.
	Engine   string `json:"engine"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	AuthEnv  string `json:"auth_env"`
	// CAFile holds the certificates the database's own is verified by, instead of the system's.
	CAFile string `json:"ca_file"`
	// LoopbackPlaintext allows a database on a loopback address without TLS: a test, or a proxy on the same host.
	LoopbackPlaintext bool `json:"loopback_plaintext"`
	// Schemas are the schemas whose tables and views a dataset may be made over.
	Schemas []string `json:"schemas"`
	// Queries are the operator's own, by name: what a dataset may be made over when no view can be created in the source.
	Queries map[string]string `json:"queries"`
	// StatementTimeout is the seconds one statement may take (0: DefaultStatementTimeout), MaxStatements how many run at once (0:
	// DefaultMaxStatements).
	StatementTimeout int `json:"statement_timeout"`
	MaxStatements    int `json:"max_statements"`
	// DatasetsFile holds the connection's datasets, when the operator keeps them; without it they are the platform's, made in the console.
	DatasetsFile string `json:"datasets_file"`
	// Companies names where the companies' names are.
	Companies *DirectoryOptions `json:"companies"`

	// The options of an api, which has none of host, port, database, user, schemas and queries (request.go). BaseURL is where it is; Auth is how
	// the key in AuthEnv is sent: bearer, basic (the variable holds name:password), header (as it is, in AuthHeader) or none.
	BaseURL    string `json:"base_url"`
	Auth       string `json:"auth"`
	AuthHeader string `json:"auth_header"`
	// Requests are Request objects by name, each read strictly.
	Requests map[string]json.RawMessage `json:"requests"`
}

// The bounds of a connection's options.
const (
	DefaultStatementTimeout = 10 * time.Second
	MaxStatementTimeout     = r.WorkTimeout - 2*time.Second // a read must end within the work the platform gives it
	DefaultMaxStatements    = 4
	MaxMaxStatements        = 32
	MaxSchemas              = 32
	MaxQueries              = 100
	MaxQueryBytes           = 16 << 10
)

// Access is what a backend is opened with.
type Access struct {
	Host             string
	Port             int
	Database         string
	User, Password   string
	TLS              *tls.Config // nil only on a loopback address
	Schemas          []string
	Queries          map[string]string
	StatementTimeout time.Duration
	MaxStatements    int

	// Of an api; Password is its key.
	BaseURL          *url.URL
	Auth, AuthHeader string
	Requests         map[string]Request
}

// Open opens a backend. It connects to nothing: a database that is down does not stop the platform.
type Open func(Access) (Backend, error)

var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)

// errConfig is every refusal of a configuration: a fixed text naming the field, never a value.
func errConfig(field, rule string) error {
	return &ConfigError{fmt.Sprintf("%s %s", field, rule)}
}

// ConfigError is a refused configuration of a direct source: the field and the rule, never a value, so that a server may show it.
type ConfigError struct{ Text string }

func (e *ConfigError) Error() string { return "direct: " + e.Text }

// Factory is the server's AdapterFactory for the adapter `direct`: the options are read strictly, the files they name are read now, and the
// password comes from the environment variable auth_env names.
func Factory(engines map[string]Open) func(json.RawMessage, func(string) string) (r.Adapter, error) {
	return func(options json.RawMessage, getenv func(string) string) (r.Adapter, error) {
		var o Options
		if len(options) == 0 || r.DecodeStrict(bytes.NewReader(options), &o) != nil {
			return nil, errConfig("options", "must be one object of the documented fields")
		}
		return o.source(engines, getenv)
	}
}

func (o Options) source(engines map[string]Open, getenv func(string) string) (r.Adapter, error) {
	open, ok := engines[o.Engine]
	if !ok {
		names := make([]string, 0, len(engines))
		for n := range engines {
			names = append(names, n)
		}
		slices.Sort(names)
		return nil, errConfig("engine", "must be one of: "+strings.Join(names, ", "))
	}
	read := o.access
	switch o.Engine {
	case APIEngine:
		read = o.api
	case FilesEngine:
		read = o.files
	}
	a, err := read(getenv)
	if err != nil {
		return nil, err
	}
	var datasets []Published
	if o.DatasetsFile != "" {
		b, err := readFile(o.DatasetsFile, MaxDatasetsFileBytes)
		if err != nil {
			return nil, errConfig("datasets_file", "must be an absolute path to a readable regular file of at most 1 MiB that only its owner can write")
		}
		if datasets, err = DatasetsFile(bytes.NewReader(b)); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(o.Queries)+len(a.Requests))
	for n := range o.Queries {
		names = append(names, n)
	}
	for n := range a.Requests {
		names = append(names, n)
	}
	slices.Sort(names)
	if o.Companies != nil {
		if len(o.Companies.definition().Check()) > 0 {
			return nil, errConfig("companies", "must name a relation and its columns of the companies' ids and names")
		}
	}
	b, err := open(a)
	if err != nil {
		return nil, errConfig("options", "do not make a connection of the engine")
	}
	s := New(b, o.Schemas, names, o.Companies, datasets)
	fail := func(err error) (r.Adapter, error) { s.Close(); return nil, err }
	if o.Companies != nil && s.allowed(o.Companies.Relation) != "" {
		return fail(errConfig("companies.relation", "must be in one of the schemas or be one of the queries"))
	}
	for i, d := range datasets {
		if s.allowed(d.Definition.Relation) != "" {
			return fail(errConfig(fmt.Sprintf("datasets_file: datasets[%d].definition.relation", i), "must be in one of the schemas or be one of the queries"))
		}
	}
	return s, nil
}

func (o Options) access(getenv func(string) string) (Access, error) {
	a := Access{Host: o.Host, Port: o.Port, Database: o.Database, User: o.User, Schemas: slices.Clone(o.Schemas), Queries: map[string]string{}}
	refuse := func(field, rule string) (Access, error) { return Access{}, errConfig(field, rule) }
	if o.BaseURL != "" || o.Auth != "" || o.AuthHeader != "" || len(o.Requests) > 0 {
		return refuse("base_url, auth, auth_header, requests", "are of an api and not of a database")
	}
	if !validHost(o.Host) {
		return refuse("host", "must be a host name or an IP address")
	}
	if o.Port < 1 || o.Port > 65535 {
		return refuse("port", "must be 1..65535")
	}
	if !validSourceName(o.Database) {
		return refuse("database", "must be the database's name")
	}
	if !validSourceName(o.User) {
		return refuse("user", "must be the account's name")
	}
	if !envName.MatchString(o.AuthEnv) {
		return refuse("auth_env", "must be the name of the environment variable (A-Z, 0-9, _) that holds the account's password")
	}
	if a.Password = getenv(o.AuthEnv); a.Password == "" {
		return refuse("auth_env", "names an environment variable that is not set")
	}
	if ip := net.ParseIP(o.Host); o.LoopbackPlaintext && (ip == nil || !ip.IsLoopback()) {
		return refuse("loopback_plaintext", "is only for a loopback IP address")
	}
	var err error
	if a.TLS, err = o.tls(o.Host); err != nil {
		return Access{}, err
	}
	if len(o.Schemas)+len(o.Queries) == 0 || len(o.Schemas) > MaxSchemas || len(o.Queries) > MaxQueries {
		return refuse("schemas, queries", fmt.Sprintf("must name at least one, and at most %d schemas and %d queries", MaxSchemas, MaxQueries))
	}
	seen := map[string]bool{}
	for _, s := range o.Schemas {
		if !validSourceName(s) || seen[s] {
			return refuse("schemas", "must be schema names, each once")
		}
		seen[s] = true
	}
	for name, text := range o.Queries {
		if !ValidID(name) || strings.TrimSpace(text) == "" || len(text) > MaxQueryBytes || strings.ContainsRune(text, 0) {
			return refuse("queries", "must be named by letters, digits, dots, underscores or hyphens and hold one SELECT of at most 16 KiB")
		}
		a.Queries[name] = text
	}
	err = o.bounds(&a)
	return a, err
}

// tls is how the source's certificate is verified, nil only for one on a loopback address that is declared to go without.
func (o Options) tls(host string) (*tls.Config, error) {
	if o.LoopbackPlaintext {
		if o.CAFile != "" {
			return nil, errConfig("ca_file", "has no meaning with loopback_plaintext")
		}
		return nil, nil
	}
	c := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if o.CAFile != "" {
		b, err := readFile(o.CAFile, 64<<10)
		if err != nil {
			return nil, errConfig("ca_file", "must be an absolute path to a readable regular file of at most 64 KiB that only its owner can write")
		}
		c.RootCAs = x509.NewCertPool()
		if !c.RootCAs.AppendCertsFromPEM(b) {
			return nil, errConfig("ca_file", "must hold at least one PEM certificate")
		}
	}
	return c, nil
}

// bounds is how long one statement or request may take, and how many run at once.
func (o Options) bounds(a *Access) error {
	a.StatementTimeout, a.MaxStatements = DefaultStatementTimeout, DefaultMaxStatements
	if o.StatementTimeout < 0 || o.StatementTimeout > int(MaxStatementTimeout/time.Second) {
		return errConfig("statement_timeout", fmt.Sprintf("must be 0 or 1..%d seconds", int(MaxStatementTimeout/time.Second)))
	}
	if o.StatementTimeout > 0 {
		a.StatementTimeout = time.Duration(o.StatementTimeout) * time.Second
	}
	if o.MaxStatements < 0 || o.MaxStatements > MaxMaxStatements {
		return errConfig("max_statements", fmt.Sprintf("must be 0 or 1..%d", MaxMaxStatements))
	}
	if o.MaxStatements > 0 {
		a.MaxStatements = o.MaxStatements
	}
	return nil
}

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

func validHost(s string) bool { return net.ParseIP(s) != nil || hostPattern.MatchString(s) }

// readFile reads a file the configuration names: absolute and clean, not a symbolic link, regular, of at most max bytes, and not writable by
// its group or by others: what a dataset reads is decided in it.
func readFile(name string, max int64) ([]byte, error) {
	if !path.IsAbs(name) || path.Clean(name) != name {
		return nil, os.ErrInvalid
	}
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.Join(os.ErrInvalid, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > max || info.Mode().Perm()&0o022 != 0 {
		return nil, os.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, os.ErrInvalid
	}
	return b, nil
}
