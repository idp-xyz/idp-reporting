// reporting-demo is explicitly limited to local contract-simulator qualification.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/adapters/contractsim/pgsource"
	"idp.local/reporting/console"
	"idp.local/reporting/dashboards"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/embedding"
	"idp.local/reporting/export/pdf"
	"idp.local/reporting/export/xlsx"
	"idp.local/reporting/fills"
	"idp.local/reporting/identity/signin"
	"idp.local/reporting/issuance"
	"idp.local/reporting/labels/phi"
	"idp.local/reporting/layouts"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/storage/objects"
	"idp.local/reporting/storage/postgres"
	"idp.local/reporting/transport/httpapi"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	if e := run(); e != nil {
		log.Print(e)
		os.Exit(1)
	}
}

// openFailure is what the demo says when a fixture store cannot be opened. When the error is one of
// the platform's own refusals its message is kept: it names the reason and the remedy (the
// precondition of migration 004 with its `down --to 2 --accept-data-loss`, a schema older than the
// binary's, a database that is not a fixture one) and carries nothing of the connection. Any other
// error, a connection failure for one, may carry the connection's details and is reduced to the
// generic text.
func openFailure(generic string, e error) error {
	for _, own := range []error{r.ErrDenied, r.ErrIntegrity, r.ErrInvalid, r.ErrConflict} {
		if errors.Is(e, own) {
			return fmt.Errorf("%s: %w", generic, e)
		}
	}
	return errors.New(generic)
}

// sweeper is what the worker loop sweeps with: the service.
type sweeper interface {
	Sweep(context.Context, r.SweepOptions) (r.SweepResult, error)
}

// sweepLoop runs a retention sweep (S04-B) every interval with the default grace and batch until the context ends. What it logs is counts
// only: the demo's store is the guarded fixture, whose connection may delete; a server connected as the application role cannot (it
// has no DELETE) and sweeps through `reporting-migrate sweep` instead. A sweep that fails is logged without its error, which may carry
// the connection's details, and the next one goes on; the sweeps ledger holds what was done.
func sweepLoop(ctx context.Context, s sweeper, interval time.Duration, logf func(string, ...any)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			res, e := s.Sweep(ctx, r.SweepOptions{})
			if e != nil && ctx.Err() != nil {
				return
			}
			// The object store's counts (S04-E) are logged only when there are some, so that a deployment without one logs what it did.
			objects := ""
			if res.Objects+res.Orphans+res.ObjectsLeft > 0 {
				objects = fmt.Sprintf("; objects: %d deleted, %d orphans deleted, %d left for the next reconciliation", res.Objects, res.Orphans, res.ObjectsLeft)
			}
			switch {
			case e != nil:
				logf("retention sweep stopped; it had deleted %d artifacts and %d snapshots and reduced %d job payloads%s", res.Artifacts, res.Snapshots, res.Jobs, objects)
			case res.Artifacts+res.Snapshots+res.Jobs+res.Objects+res.Orphans+res.ObjectsLeft > 0:
				logf("retention sweep: %d artifacts and %d snapshots deleted, %d job payloads reduced%s", res.Artifacts, res.Snapshots, res.Jobs, objects)
			}
		}
	}
}

// embedConfig reads the -embed-origin flags: the origins that may frame the embed pages of an integration, exact (https://host[:port], or
// http://127.0.0.1:port in this demo). An origin that is not one, or an integration the demo does not have, is an error, so that a typo
// stops the start instead of silently allowing nothing, or something else.
func embedConfig(values []string, integrations []string) (*embedding.Config, error) {
	config, err := embedding.Parse(values, embedding.Options{LoopbackHTTP: true})
	if err != nil {
		return nil, fmt.Errorf("-embed-origin: %w", err)
	}
	for _, integration := range config.Integrations() {
		if !slices.Contains(integrations, integration) {
			return nil, fmt.Errorf("-embed-origin: integration %q is not one of this demo's", integration)
		}
	}
	return config, nil
}

// quotaConfig reads the -quota-* flags (S04-D): zero is the default of each, a value outside its bounds stops the start with the flag's
// name and the bounds, before anything is opened.
func quotaConfig(jobs, results, admissions, queries int) (r.Quotas, error) {
	for _, f := range []struct {
		name     string
		v, bound int
	}{{"-quota-jobs", jobs, r.MaxJobsInFlight}, {"-quota-results", results, r.MaxStoredResults}, {"-quota-admissions", admissions, r.MaxAdmissionsPerHour}, {"-quota-queries", queries, r.MaxQueriesInFlight}} {
		if f.v < 0 || f.v > f.bound {
			return r.Quotas{}, fmt.Errorf("%s must be 0 (the default) or between 1 and %d", f.name, f.bound)
		}
	}
	return r.Quotas{JobsInFlight: jobs, StoredResults: results, AdmissionsPerHour: admissions, QueriesInFlight: queries}.Resolved()
}

// maxInFlightConfig reads -max-in-flight (S04-G): zero is the default, 128; a value outside 1..4096 stops the start with the flag's name.
func maxInFlightConfig(n int) (int, error) {
	if n < 0 || n > httpapi.MaxMaxInFlight {
		return 0, fmt.Errorf("-max-in-flight must be 0 (the default) or between 1 and %d", httpapi.MaxMaxInFlight)
	}
	if n == 0 {
		return httpapi.DefaultMaxInFlight, nil
	}
	return n, nil
}

// openObjectStore reads the object store flags and the environment and, when the store is configured, reaches its bucket: when HEAD bucket
// fails the server does not start, with a text that names the bucket and the status and nothing of the endpoint or the keys. The memory
// store keeps content inline whatever is configured (it is the explicit ephemeral store), so the two together are refused rather than
// silently ignored. A nil store, and no error, is the demo as it was: files inline in the rows.
func openObjectStore(flags *objects.Flags, getenv func(string) string, useMemory bool) (r.ObjectStore, error) {
	client, e := flags.Client(getenv)
	if e != nil || client == nil {
		return nil, e
	}
	if useMemory {
		return nil, fmt.Errorf("the object store flags do not apply to -memory, which keeps artifact files inline in memory")
	}
	startup, cancel := context.WithTimeout(context.Background(), objects.StartupTimeout)
	defer cancel()
	if e = objects.CheckAtStart(startup, client); e != nil {
		return nil, e
	}
	return client, nil
}

// previousTokensEnv names the optional older demo tokens (S04-H): comma-separated, newest first, whose cursors are still accepted so that a
// rotation of the demo token can be rehearsed. They only verify; the current token signs.
const previousTokensEnv = "REPORTING_DEMO_PREVIOUS_TOKENS"

// colleagueTokenEnv names the optional token of a second person of the demo's tenant (S12-D): subject user_b, the same issuer and the
// same source grants as user_a. It exists so that what needs two people (the team space's approval, ADR 0018) can be shown and measured
// in the demo; without it the demo has one person, as before. It must differ from the demo token and be at least 32 characters.
const colleagueTokenEnv = "REPORTING_DEMO_COLLEAGUE_TOKEN"

// colleagueSubject is the colleague's subject.
const colleagueSubject = "user_b"

// readerTokenEnv names the optional token of a third person of the demo's tenant (S28-C): subject user_c, who holds the viewer role and no
// other, with the same source grants. It exists so that what a reader of reports sees and can do can be shown and measured.
const readerTokenEnv = "REPORTING_DEMO_READER_TOKEN"

// readerSubject is the reader's subject.
const readerSubject = "user_c"

// demoAuthenticate answers the demo's authenticator: the demo token's person, and the colleague's and the reader's when their tokens are set.
func demoAuthenticate(secret, colleague, reader string, p r.Principal) (httpapi.Authenticate, error) {
	first, e := httpapi.DemoBearer(secret, p)
	if e != nil {
		return nil, e
	}
	known, people := []string{secret}, []httpapi.Authenticate{first}
	for _, v := range []struct {
		env, token string
		person     r.Principal
	}{{colleagueTokenEnv, colleague, colleaguePrincipal(p)}, {readerTokenEnv, reader, readerPrincipal(p)}} {
		if v.token == "" {
			continue
		}
		if slices.Contains(known, v.token) || len(v.token) < 32 {
			return nil, fmt.Errorf("%s must be at least 32 characters and differ from the demo's other tokens", v.env)
		}
		next, e := httpapi.DemoBearer(v.token, v.person)
		if e != nil {
			return nil, e
		}
		known, people = append(known, v.token), append(people, next)
	}
	return func(req *http.Request) (got r.Principal, err error) {
		for _, person := range people {
			if got, err = person(req); err == nil {
				return got, nil
			}
		}
		return got, err
	}, nil
}

// colleaguePrincipal is the demo's person with the colleague's subject.
func colleaguePrincipal(p r.Principal) r.Principal {
	c := p
	c.Identity.Subject = colleagueSubject
	c.Integrations = slices.Clone(p.Integrations)
	c.Roles = nil // the default roles, whatever -administrator gives user_a
	if readsItself(p.Integrations) {
		c.Roles = append(slices.Clone(r.DefaultRoles), r.RoleModeler) // a dataset's second person
	}
	return c
}

// readerPrincipal is the demo's person with the reader's subject and the viewer role alone.
func readerPrincipal(p r.Principal) r.Principal {
	c := colleaguePrincipal(p)
	c.Identity.Subject = readerSubject
	c.Roles = []string{r.RoleViewer}
	return c
}

// resolvePerson is the demo person an identity is (S18-A): what a scheduled run of theirs acts as.
func resolvePerson(people []r.Principal, i r.Identity) (r.Principal, bool) {
	for _, q := range people {
		if q.Identity == i {
			q.Integrations = slices.Clone(q.Integrations)
			q.Roles = slices.Clone(q.Roles)
			return q, true
		}
	}
	return r.Principal{}, false
}

// demoAdminView is the demo's answer to the administrator's view (S18-B): its connections (the contract simulators of its tenant), its people
// as bindings of the demo token's client, and the scheduled reports' state. The demo has no webhook and no browser sign-in of its own.
func demoAdminView(p r.Principal, people []r.Principal, schedules *r.Schedules, started time.Time, kept bool) httpapi.AdminView {
	return func(_ context.Context, tenant string) (httpapi.AdminConfiguration, error) {
		v := httpapi.AdminConfiguration{Tenant: tenant, Version: "demo", StartedAt: started.Format(time.RFC3339), BindingsLoadedAt: started.Format(time.RFC3339)}
		if tenant != p.Tenant {
			return v, nil
		}
		for _, id := range p.Integrations {
			if id == directIntegration || id == filesIntegration {
				v.Connections = append(v.Connections, httpapi.AdminConnection{Integration: id, SourceTenant: "tenant_a", Adapter: "direct", KeptResults: true})
				continue
			}
			v.Connections = append(v.Connections, httpapi.AdminConnection{Integration: id, SourceTenant: "tenant_a", Adapter: "contract-simulator", KeptResults: kept})
		}
		for _, q := range people {
			b := httpapi.AdminBinding{Subject: q.Subject, ClientID: "reporting-demo", Integrations: slices.Clone(q.Integrations), Roles: slices.Clone(q.Roles)}
			for _, id := range []string{directIntegration, filesIntegration} {
				if slices.Contains(q.Integrations, id) {
					if b.Companies == nil {
						b.Companies = map[string][]string{}
					}
					b.Companies[id] = slices.Clone(directRights[q.Subject])
				}
			}
			v.Bindings = append(v.Bindings, b)
		}
		if schedules != nil {
			v.Schedules = httpapi.AdminSchedules{Enabled: true, PerIdentity: schedules.Limit()}
		}
		return v, nil
	}
}

// maxPreviousTokens is the ring's size, 4, less the current key.
const maxPreviousTokens = r.MaxCursorKeys - 1

// demoCursorKey is the demo's cursor key for one token: unchanged since S01, so that a single token keeps the cursors it always had.
func demoCursorKey(token string) []byte {
	key := sha256.Sum256([]byte("reporting-demo-cursor-v1:" + token))
	return key[:]
}

// demoCursorKeys derives the demo's cursor key ring from the current token and the optional previous ones (S04-H). A refusal names the
// variable and the position of the entry, never a token or a key.
func demoCursorKeys(current, previous string) ([][]byte, error) {
	if len(current) < 32 {
		return nil, fmt.Errorf("REPORTING_DEMO_TOKEN must contain at least 32 characters")
	}
	ring := [][]byte{demoCursorKey(current)}
	if previous == "" {
		return ring, nil
	}
	entries := strings.Split(previous, ",")
	if len(entries) > maxPreviousTokens {
		return nil, fmt.Errorf("%s holds at most %d tokens", previousTokensEnv, maxPreviousTokens)
	}
	tokens := []string{current}
	for i, token := range entries {
		if len(token) < 32 {
			return nil, fmt.Errorf("%s entry %d must contain at least 32 characters", previousTokensEnv, i+1)
		}
		if slices.Contains(tokens, token) {
			return nil, fmt.Errorf("%s entry %d repeats another token", previousTokensEnv, i+1)
		}
		tokens = append(tokens, token)
		ring = append(ring, demoCursorKey(token))
	}
	return ring, nil
}

// demoSources are the simulated products the demo serves, in the order it lists them: the receivables, the shipments of a day, and the
// transit of each shipment (S26-C), whose columns hold instants and a metric that is no sum.
var demoSources = []struct {
	integration string
	build       func() *contractsim.Simulator
	grant       func() contractsim.Grant
}{
	{contractsim.FinanceIntegration, contractsim.Financial, contractsim.DefaultGrant},
	{contractsim.ShipmentIntegration, contractsim.Shipment, func() contractsim.Grant {
		grant := contractsim.DefaultGrant()
		grant.CurrencyPolicy = nil
		return grant
	}},
	{contractsim.TransitIntegration, contractsim.Transit, contractsim.TransitGrant},
}

func run() error {
	profile := flag.String("profile", "", "required: contract-simulator")
	listen := flag.String("listen", "127.0.0.1:7810", "loopback address only")
	useMemory := flag.Bool("memory", false, "explicit ephemeral query/job store; loses query/job data on restart")
	initialize := flag.Bool("initialize-fixture", false, "initialize guarded reporting_test_s01 PostgreSQL fixture")
	pauseWorkers := flag.Bool("pause-workers", false, "explicit recovery fixture: admit jobs without worker execution")
	sweepInterval := flag.Duration("sweep-interval", 10*time.Minute, "retention sweep (S04-B) every interval in the worker loop: expired artifacts and snapshots are deleted once 24 hours past their expiry; 0 disables it")
	administrator := flag.Bool("administrator", false, "S18-B: the demo token's person (user_a) also holds the administrator role (the tenant's audit, the 管理 page); the colleague keeps the default roles")
	scheduleInterval := flag.Duration("schedule-interval", 30*time.Second, "scheduled reports (S16-A): a pass of the scheduler every interval; 0 turns the schedules (routes and scheduler) off")
	scopeLifetime := flag.Duration("scope-lifetime", 0, "S25-C (ADR 0026): the demo's sources vouch for the scope of each read this long from its preparation, so that scheduled results, export files and issued documents outlive the ten minutes a read lasts (results at most 7 days after it); 0, the default, vouches for nothing; at most 87600h")
	directSource := flag.String("direct", "", "S31-C (ADR 0032): one more product, "+directIntegration+", that the platform reads itself: \"demonstration\" for synthetic tables in memory, or the path of a file with the options object of a reporting-server direct connection (a real database, its password in the variable the options name); user_a and the colleague may then define datasets")
	lines := flag.Int("lines", 0, "S29 (ADR 0033): one more product, "+contractsim.LinesIntegration+", whose one dataset has so many lines and declares a large read; 0 is none, 1001..1000000")
	manualFiles := flag.Bool("files", false, "S31-F (ADR 0012): one more product, "+filesIntegration+", whose tables are what people paste into the platform; user_a and the colleague give and confirm them")
	printing := flag.String("phi", "", "L2 (ADR 0035): the address of a local PHI Control that draws and prints labels, http:// on a loopback IP or https://; its key is read from "+phiKeyEnv)
	printingTenant := flag.String("phi-tenant", "default", "with -phi: PHI's name of the demo's tenant")
	printingSites := flag.String("phi-sites", "default", "with -phi (L4): PHI's names of the sites labels may be printed at, with commas between them")
	layoutDir := flag.String("layout-directory", "", "optional private single-process layout directory (0700)")
	dashboardDir := flag.String("dashboard-directory", "", "optional private single-process dashboard directory (0700)")
	typst := flag.String("pdf-typst", "", "optional pinned Typst binary; with -pdf-typst-sha256 and -pdf-fonts enables PDF export")
	typstSum := flag.String("pdf-typst-sha256", "", "SHA-256 of the -pdf-typst binary in lowercase hex")
	pdfFonts := flag.String("pdf-fonts", "", "directory holding the only fonts PDF export may use")
	templateDir := flag.String("template-directory", "", "optional private single-process document template directory (0700)")
	assetDir := flag.String("background-directory", "", "optional private immutable PNG background directory (0700); it also holds the private images of schema 2.1 templates, in its images subdirectory")
	var embedOrigins []string
	quotaJobs := flag.Int("quota-jobs", 0, "quota per identity: queued and running jobs (S04-D); 0 is the default, 8; 1..1000")
	quotaResults := flag.Int("quota-results", 0, "quota per identity: snapshots and export files not yet expired (S04-D; the files of issued documents are not counted, S25-B1); 0 is the default, 512; 1..100000")
	quotaAdmissions := flag.Int("quota-admissions", 0, "quota per identity: jobs admitted in the last hour (S04-D); 0 is the default, 120; 1..100000")
	quotaQueries := flag.Int("quota-queries", 0, "quota per identity: POST /queries and snapshot row reads running at once in this process (S04-G); 0 is the default, 4; 1..64")
	maxInFlight := flag.Int("max-in-flight", 0, "API requests worked on at once in this process (S04-G); beyond it a request is answered 503 OVERLOADED with Retry-After: 1; 0 is the default, 128; 1..4096")
	objectStore := objects.Register(flag.CommandLine)
	var signIn signin.Config
	flag.StringVar(&signIn.AuthorizationEndpoint, "sign-in-authorization-endpoint", "", "optional browser sign-in (S15-A, ADR 0019) for a local fake provider: its authorization endpoint (http:// on a loopback IP or https://); with the four other -sign-in flags")
	flag.StringVar(&signIn.TokenEndpoint, "sign-in-token-endpoint", "", "the fake provider's token endpoint; it must answer the demo's bearer secret as the access token, the only one the demo accepts")
	flag.StringVar(&signIn.ClientID, "sign-in-client-id", "", "the console's client id at the fake provider")
	flag.StringVar(&signIn.RedirectURI, "sign-in-redirect-uri", "", "the console's address as registered at the fake provider: http://127.0.0.1:port/console/")
	flag.StringVar(&signIn.Scope, "sign-in-scope", "openid", "the scope the console asks for")
	flag.BoolVar(&signIn.PasteFallback, "sign-in-paste-fallback", false, "keep the paste-a-token form under the sign-in button")
	flag.StringVar(&signIn.CA, "sign-in-ca", "", "optional PEM file of the CA of an https:// fake provider")
	flag.Func("embed-origin", "repeatable integration=origin: a page of that origin may show the embed pages of that integration in a frame (ADR 0006); an https origin as https://host[:port], or http://127.0.0.1:port for a local product page", func(value string) error {
		embedOrigins = append(embedOrigins, value)
		return nil
	})
	if e := objects.RefuseCredentialFlags(os.Args[1:]); e != nil {
		return e
	}
	flag.Parse()
	if *profile != "contract-simulator" {
		return fmt.Errorf("profile must explicitly be contract-simulator")
	}
	host, _, e := net.SplitHostPort(*listen)
	if e != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return fmt.Errorf("loopback listen address required")
	}
	if *scheduleInterval < 0 {
		return fmt.Errorf("-schedule-interval must be 0 (off) or positive")
	}
	if *scopeLifetime < 0 || *scopeLifetime > r.DefaultIssuedRetention {
		return fmt.Errorf("-scope-lifetime must be 0 (the sources vouch for nothing) or at most %s", r.DefaultIssuedRetention)
	}
	if *sweepInterval < 0 {
		return fmt.Errorf("-sweep-interval must be 0 (off) or positive")
	}
	quotas, e := quotaConfig(*quotaJobs, *quotaResults, *quotaAdmissions, *quotaQueries)
	if e != nil {
		return e
	}
	inFlight, e := maxInFlightConfig(*maxInFlight)
	if e != nil {
		return e
	}
	// The demo is loopback-only, so a fake provider on a loopback IP may speak plain HTTP; the client secret is the environment's.
	var signInClient *signin.Client
	if signIn.AuthorizationEndpoint != "" || signIn.TokenEndpoint != "" || signIn.ClientID != "" || signIn.RedirectURI != "" {
		signIn.LoopbackHTTP = true
		signIn.ClientSecret = os.Getenv(signin.ClientSecretEnv)
		if signInClient, e = signin.New(signIn); e != nil {
			return fmt.Errorf("the -sign-in flags are refused: %w", e)
		}
	}
	// The object store (S04-E): read and refused before anything is opened, and reached before the server starts.
	objectBucket, e := openObjectStore(objectStore, os.Getenv, *useMemory)
	if e != nil {
		return e
	}
	secret := os.Getenv("REPORTING_DEMO_TOKEN")
	colleague, reader := os.Getenv(colleagueTokenEnv), os.Getenv(readerTokenEnv)
	cursorKeys, e := demoCursorKeys(secret, os.Getenv(previousTokensEnv))
	if e != nil {
		return e
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var repo r.Repository
	p := contractsim.DemoPrincipal()
	p.Integrations = nil
	for _, d := range demoSources {
		p.Integrations = append(p.Integrations, d.integration)
	}
	if *directSource != "" {
		p.Integrations = append(p.Integrations, directIntegration)
	}
	if *manualFiles {
		p.Integrations = append(p.Integrations, filesIntegration)
	}
	if *lines != 0 {
		if *lines <= r.MaxRows || *lines > r.MaxLargeRows {
			return fmt.Errorf("-lines must be 0 (none) or between %d and %d", r.MaxRows+1, r.MaxLargeRows)
		}
		p.Integrations = append(p.Integrations, contractsim.LinesIntegration)
	}
	if readsItself(p.Integrations) {
		p.Roles = append(slices.Clone(r.DefaultRoles), r.RoleModeler)
	}
	if *administrator {
		p.Roles = slices.Clone(r.AllRoles)
	}
	started := time.Now().UTC()
	// Read before anything is opened: a malformed origin, or an integration this demo does not have, stops the start.
	people := []r.Principal{p}
	if colleague != "" {
		people = append(people, colleaguePrincipal(p))
	}
	if reader != "" {
		people = append(people, readerPrincipal(p))
	}
	embed, e := embedConfig(embedOrigins, p.Integrations)
	if e != nil {
		return e
	}
	var connections []r.Connection
	connect := func(integration string, a r.Adapter) {
		connections = append(connections, r.Connection{Tenant: p.Tenant, Integration: integration, SourceTenant: "tenant_a", Adapter: a})
	}
	if *useMemory {
		if *initialize {
			return r.ErrInvalid
		}
		repo = memory.New(time.Now)
		for _, d := range demoSources {
			simulator := d.build()
			simulator.SetScopeLifetime(*scopeLifetime)
			for _, person := range people {
				simulator.Grant(contractsim.DemoOwner(person, d.integration), d.grant())
			}
			connect(d.integration, simulator)
		}
	} else {
		dsn := os.Getenv("REPORTING_S01_TEST_DSN")
		if dsn == "" {
			return fmt.Errorf("set REPORTING_S01_TEST_DSN for a guarded fixture, or explicitly choose -memory")
		}
		dbctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		store, e := postgres.Open(dbctx, dsn, *initialize, postgres.WithObjects(objectBucket))
		if e != nil {
			return openFailure("guarded fixture could not be opened", e)
		}
		defer store.Close()
		repo = store
		source, e := pgsource.Open(dbctx, os.Getenv("REPORTING_S01_SOURCE_DSN"), *initialize)
		if e != nil {
			return openFailure("separate durable source fixture could not be opened", e)
		}
		defer source.Close()
		source.SetScopeLifetime(*scopeLifetime)
		for _, d := range demoSources {
			if e = source.EnsureFixture(dbctx, d.integration, "tenant_a", d.build().Fixture()); e != nil {
				return fmt.Errorf("source fixture could not be ensured")
			}
			for _, person := range people {
				if e = source.EnsureGrant(dbctx, r.SourceContext{Owner: contractsim.DemoOwner(person, d.integration), SourceTenant: "tenant_a"}, d.grant()); e != nil {
					return fmt.Errorf("source fixture grant could not be ensured")
				}
			}
			connect(d.integration, source)
		}
	}
	if *directSource != "" {
		source, e := openDirect(ctx, *directSource, repo, p.Identity, started)
		if e != nil {
			return e
		}
		defer source.Close()
		connect(directIntegration, source)
	}
	if *manualFiles {
		source, e := openFiles(repo, p.Identity)
		if e != nil {
			return e
		}
		defer source.Close()
		connect(filesIntegration, source)
	}
	if *lines != 0 {
		simulator := contractsim.Lines(*lines, *lines)
		simulator.SetScopeLifetime(*scopeLifetime)
		for _, person := range people {
			simulator.Grant(contractsim.DemoOwner(person, contractsim.LinesIntegration), contractsim.LinesGrant())
		}
		connect(contractsim.LinesIntegration, simulator)
	}
	formats := map[string]r.WorkbookWriter{}
	var renderer *pdf.Writer // table exports and document previews share one Typst
	switch {
	case *typst != "" && *typstSum != "" && *pdfFonts != "":
		w, err := pdf.New(pdf.Config{Typst: *typst, TypstSHA256: *typstSum, FontDir: *pdfFonts})
		if err != nil {
			return fmt.Errorf("PDF export could not start: %w", err)
		}
		formats["pdf"], renderer = w, w
	case *typst != "" || *typstSum != "" || *pdfFonts != "":
		return fmt.Errorf("PDF export needs -pdf-typst, -pdf-typst-sha256 and -pdf-fonts together")
	}
	// The template and background stores open before the service: the worker issues from them.
	var assets *doctemplates.Assets
	if *assetDir != "" {
		var err error
		if assets, err = doctemplates.OpenAssets(*assetDir); err != nil {
			return err
		}
		defer assets.Close()
		if renderer != nil {
			assets.Fits = renderer.BackgroundFits
			assets.Images.Fits = renderer.ImageFits
		}
	}
	var templates *doctemplates.Store
	if *templateDir != "" {
		var err error
		if templates, err = doctemplates.Open(*templateDir); err != nil {
			return err
		}
		defer templates.Close()
	}
	var issuer r.Issuer
	var printer r.Printer
	if templates != nil && renderer != nil {
		v, err := issuance.New(templates, assets, renderer)
		if err != nil {
			return err
		}
		issuer, printer = v, v
	}
	s, e := r.NewService(r.Config{Repository: repo, Connections: connections, CursorKeys: cursorKeys, Writer: xlsx.Writer{}, Formats: formats, Issuer: issuer, Printer: printer, Quotas: quotas, Objects: objectBucket})
	if e != nil {
		return e
	}
	auth, e := demoAuthenticate(secret, colleague, reader, p)
	if e != nil {
		return e
	}
	var layoutStores []*layouts.Store
	if *layoutDir != "" {
		store, err := layouts.Open(*layoutDir)
		if err != nil {
			return err
		}
		defer store.Close()
		layoutStores = append(layoutStores, store)
	}
	handler, e := httpapi.Handler(s, auth, layoutStores...)
	if e != nil {
		return e
	}
	if *dashboardDir != "" {
		store, err := dashboards.Open(*dashboardDir)
		if err != nil {
			return err
		}
		defer store.Close()
		handler, err = httpapi.WithDashboards(handler, s, auth, store)
		if err != nil {
			return err
		}
	}
	if assets != nil {
		if handler, e = httpapi.WithDocumentAssets(handler, s, auth, assets); e != nil {
			return e
		}
	}
	var documents httpapi.DocumentRenderer
	if renderer != nil {
		documents = renderer
		if handler, e = httpapi.WithDocumentPreviews(handler, s, auth, documents, assets); e != nil {
			return e
		}
	}
	if templates != nil {
		if handler, e = httpapi.WithDocumentTemplates(handler, s, auth, templates, documents, assets); e != nil {
			return e
		}
	}
	// ADR 0041: the templates that people fill in, and what they filled in, in the demo's store.
	if store, ok := repo.(fills.Store); ok && templates != nil {
		if handler, e = httpapi.WithFills(handler, auth, httpapi.FillParts{Store: store, Templates: templates, Renderer: documents, Assets: assets}); e != nil {
			return e
		}
	}
	// S28-A: the reports, in the demo's store.
	if store, ok := repo.(reports.Store); ok {
		if handler, e = httpapi.WithReports(handler, s, auth, store, templates); e != nil {
			return e
		}
		// S32-A: the prints of a report's run.
		if s.CanPrint() {
			if handler, e = httpapi.WithPrints(handler, s, auth, store, templates, assets, renderer, pdf.MaxPrintSize); e != nil {
				return e
			}
		}
	}
	if readsItself(p.Integrations) {
		if handler, e = httpapi.WithDatasets(handler, s, auth, repo.(datasetStore)); e != nil {
			return e
		}
	}
	// L2, L4: the labels, in the demo's store. Without -phi the page says that there is no PHI.
	if handler, e = withLabels(handler, auth, repo, p.Tenant, *printing, phi.Tenant{Name: *printingTenant, Sites: strings.Split(*printingSites, ",")}); e != nil {
		return e
	}
	if len(embed.Integrations()) > 0 {
		if handler, e = httpapi.WithEmbedding(handler, s, auth, embed); e != nil {
			return e
		}
	}
	// S16-A: the scheduled reports, in the demo's store; a run acts as the demo person it belongs to (S18-A: the colleague's too), as this
	// process binds them.
	var schedules *r.Schedules
	if store, ok := repo.(r.ScheduleStore); ok && *scheduleInterval > 0 {
		o := r.ScheduleOptions{Store: store, Resolve: func(i r.Identity) (r.Principal, bool) { return resolvePerson(people, i) }}
		if log, ok := repo.(r.AuditLog); ok {
			o.Audit = log
		}
		if kept, ok := repo.(reports.Store); ok {
			o.Reports = reports.Scheduled{Store: kept, Catalog: s.Catalog}
		}
		if schedules, e = r.NewSchedules(s, o); e != nil {
			return e
		}
		if handler, e = httpapi.WithSchedules(handler, s, auth, schedules); e != nil {
			return e
		}
	}
	// S18-B: the administrator's read-only view of the demo's configuration (its two connections and its people).
	if handler, e = httpapi.WithAdministration(handler, auth, demoAdminView(p, people, schedules, started, *scopeLifetime > 0)); e != nil {
		return e
	}
	// S12-B: the demo records people's actions in its store too (memory, or the fixture database).
	if log, ok := repo.(r.AuditLog); ok {
		handler = httpapi.WithAudit(handler, log)
	}
	if signInClient != nil {
		if handler, e = httpapi.WithSignIn(handler, signInClient, auth); e != nil {
			return e
		}
	}
	// The cap on requests in flight wraps the API alone, under the console, whose static pages are not what it protects (S04-G).
	if handler, e = httpapi.WithMaxInFlight(handler, inFlight); e != nil {
		return e
	}
	handler, e = console.HandlerWithEmbedding(handler, embed)
	if e != nil {
		return e
	}
	server := &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 25 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	listener, e := net.Listen("tcp", *listen)
	if e != nil {
		return e
	}
	defer listener.Close()
	var workers sync.WaitGroup
	if !*pauseWorkers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if _, e := s.RunOne(ctx); e != nil && !errors.Is(e, context.Canceled) {
						log.Print("contract-simulator task stopped; inspect the private job error code")
					}
				}
			}
		}()
	}
	if !*pauseWorkers && *sweepInterval > 0 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			sweepLoop(ctx, s, *sweepInterval, log.Printf)
		}()
	}
	if !*pauseWorkers && schedules != nil {
		workers.Add(1)
		go func() {
			defer workers.Done()
			ticker := time.NewTicker(*scheduleInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if _, e := schedules.Tick(ctx); e != nil && !errors.Is(e, context.Canceled) {
						log.Print("the scheduler's pass stopped; it runs again at the next interval")
					}
				}
			}
		}()
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("S01-B CONTRACT SIMULATORS ONLY; memory=%t; paused=%t; pdf=%t; issuance=%t; sweep=%s; objects=%t; cursor-keys=%d; pid=%d; listening at http://%s", *useMemory, *pauseWorkers, formats["pdf"] != nil, issuer != nil, *sweepInterval, objectBucket != nil, len(cursorKeys), os.Getpid(), listener.Addr())
	e = server.Serve(listener)
	stop()
	workers.Wait()
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
