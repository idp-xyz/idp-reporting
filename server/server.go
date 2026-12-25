package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"idp.local/reporting/adapters/direct"
	"idp.local/reporting/console"
	"idp.local/reporting/dashboards"
	"idp.local/reporting/delivery"
	"idp.local/reporting/delivery/email"
	"idp.local/reporting/delivery/webhook"
	"idp.local/reporting/doctemplates"
	"idp.local/reporting/export/pdf"
	"idp.local/reporting/export/xlsx"
	"idp.local/reporting/identity/accessjwt"
	"idp.local/reporting/identity/signin"
	"idp.local/reporting/issuance"
	"idp.local/reporting/labels"
	"idp.local/reporting/labels/phi"
	"idp.local/reporting/layouts"
	"idp.local/reporting/privatedocs"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/reports"
	"idp.local/reporting/storage/objects"
	"idp.local/reporting/storage/postgres"
	"idp.local/reporting/transport/httpapi"
)

// Store is what the server needs of its platform store: the repository, the readiness check of S05-A, the ledger's version for the start line,
// and Close. *postgres.Store opened by OpenProduction is the production one.
type Store interface {
	r.Repository
	// Ready is "" when the store answers, its ledger is at the binary's version and the role check is clean, else "store", "schema" or "roles".
	Ready(context.Context) string
	LedgerVersion(context.Context) (int, error)
	// The audit of people's actions (S12-B, migration 012).
	r.AuditLog
	// The scheduled reports and their runs (S16-A, migration 013).
	r.ScheduleStore
	// The reports of every space (S28-A, migration 017).
	reports.Store
	// The reads of the direct sources (S31-A, migration 018).
	direct.ReadStore
	// The datasets made in the platform (S31-B, migration 019).
	direct.DatasetStore
	// The files people keep in the platform (S31-F, migration 020).
	direct.FileStore
	// The labels, and what PHI is to be told of them (L2, migration 025).
	labels.Store
	labels.Outbox
	// Designs answers the backend of one of the private stores in this store (S11-B: design_store database).
	Designs(store string) (privatedocs.Backend, error)
	Close()
}

var _ Store = (*postgres.Store)(nil)

// ErrDrainTimeout is what Run returns when the drain used up shutdown_grace: a request or a worker was still busy. The exit code is 2.
var ErrDrainTimeout = errors.New("the drain ran out of shutdown_grace")

// StartError is a refusal to start. Its text is fixed: the step that failed and a reason that names configuration fields, never a value read
// from a secret, a file's content, a connection string or an adapter's error. The exit code is 1.
type StartError struct {
	Step   string
	Reason string
}

func (e *StartError) Error() string {
	return fmt.Sprintf("reporting-server: start refused at step %q: %s", e.Step, e.Reason)
}

// The steps of a start, in order.
const (
	StepConfig      = "configuration"
	StepSecrets     = "secrets"
	StepCursorRing  = "cursor keys"
	StepIssuer      = "issuer"
	StepSignIn      = "sign in"
	StepAdapters    = "adapters"
	StepStore       = "store"
	StepObjectStore = "object store"
	StepPDF         = "pdf"
	StepDirectories = "private directories"
	StepService     = "service"
	StepListen      = "listen"
)

func refuse(step string, reason string) error { return &StartError{Step: step, Reason: reason} }

// ReloadError is a refused reload; the previous issuer configuration stays in force. Code is one of the Code* constants.
type ReloadError struct{ Code string }

func (e *ReloadError) Error() string { return "reload refused: " + e.Code }

// Option changes how Start works; the exported ones are for tests (their names end in ForTests) and are not reachable from the shipped command.
type Option func(*options)

type options struct {
	store         Store
	insecureStore bool
	now           func() time.Time
	graceTimer    func(time.Duration) (<-chan time.Time, func())
	poll          time.Duration
	sweepTicker   func(time.Duration) (<-chan time.Time, func())
	scheduleTick  func(time.Duration) (<-chan time.Time, func())
	clearTick     func(time.Duration) (<-chan time.Time, func())
	webhookRT     http.RoundTripper
	labelTick     func(time.Duration) (<-chan time.Time, func())
	hooks         *Hooks
}

// Hooks are the signals a test uses instead of sleeping. Every field may be nil.
type Hooks struct {
	// Started receives the server once it accepts connections (buffered, so that Start never waits on it).
	Started chan *Server
	// DrainBegan is closed when the drain begins: readiness already says draining and the loops are told to stop.
	DrainBegan chan struct{}
	// ListenerClosed is closed when the listener has been closed by the drain: a new connection is refused from then on.
	ListenerClosed chan struct{}
	// Reloaded receives (buffered) after each Reload, whatever its outcome.
	Reloaded chan struct{}
	// Swept receives (buffered) after each pass of the sweep loop.
	Swept chan struct{}
	// Scheduled receives (buffered) after each pass of the scheduler (S16-A).
	Scheduled chan struct{}
	// Labelled receives (buffered) after each pass of the labels' sender (L2).
	Labelled chan struct{}
}

// Server is a running (or draining) server.
type Server struct {
	cfg     Config
	log     *logger
	now     func() time.Time
	opts    options
	version string

	connections []r.Connection     // the connections in force, in the configuration's order; they need a restart to change
	direct      []directConnection // those the platform reads a database through itself (S31-A)
	verifier    *accessjwt.Verifier
	issuer      issuerFiles // the bindings in force and their digest (ADR 0016); replaced by a successful reload under reloadMu
	store       Store
	svc         *r.Service
	// schedules is the scheduled reports' service when the configuration has a schedules section (S16-A); nil otherwise. webhook and email say
	// which deliverers of a run's end are configured (S16-B); attempts collects what they report during a pass, for the log.
	schedules      *r.Schedules
	webhook, email bool
	attempts       attempts
	// labels sends what PHI is to be told, when the configuration has a phi section (L2); nil otherwise. labelWake starts a pass at once.
	labels    *labels.Sender
	labelWake chan struct{}
	objects   *objects.S3
	srv       *http.Server
	listener  net.Listener
	// metricsListener is the loopback listener of GET /metrics, when metrics_listen is set.
	metricsListener net.Listener
	tls             bool

	draining atomic.Bool
	requests tracker
	inflight func() int64
	reloadMu sync.Mutex
	// startedAt and bindingsLoadedAt are what the administrator's view says of the configuration in force (S18-B); the second changes with a
	// successful reload, under reloadMu.
	startedAt        time.Time
	bindingsLoadedAt time.Time
	busy             atomic.Int64 // workers and sweeps inside a call
	stored           verdict
	objectVerdict    verdict
	metrics          *metrics

	// The workers' loops stop with loopCtx (the drain's first act); the jobs they hold run on workCtx, which nothing but the end of the
	// process cancels, so that a claimed job finishes within the grace instead of being cut off and failed.
	loopCtx    context.Context
	loopCancel context.CancelFunc
	workCtx    context.Context
	workCancel context.CancelFunc
	workers    sync.WaitGroup
	cleanups   []func() // run in reverse after a clean drain, or when a start fails

	done   chan struct{}
	result error
}

// Version is the binary's version as the build recorded it ("devel" for a build without version information).
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 12 {
				return "devel+" + s.Value[:12]
			}
		}
	}
	return "devel"
}

// Run starts the server, serves until ctx ends, drains and returns: nil for a clean drain, ErrDrainTimeout for a drain that ran out of
// shutdown_grace, a *StartError for a refused start. Log lines are JSON, one per event, written to logOut.
func Run(ctx context.Context, cfg Config, reg Registry, getenv func(string) string, logOut io.Writer) error {
	s, err := Start(ctx, cfg, reg, getenv, logOut)
	if err != nil {
		return err
	}
	return s.Wait()
}

// Start does the steps of a start in order and returns when the server accepts connections. Cancelling ctx begins the drain. Wait returns
// when the drain is over.
func Start(ctx context.Context, cfg Config, reg Registry, getenv func(string) string, logOut io.Writer, opts ...Option) (*Server, error) {
	o := options{now: time.Now, poll: 200 * time.Millisecond}
	for _, f := range opts {
		f(&o)
	}
	if o.graceTimer == nil {
		o.graceTimer = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTimer(d)
			return t.C, func() { t.Stop() }
		}
	}
	if o.sweepTicker == nil {
		o.sweepTicker = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	if o.clearTick == nil {
		o.clearTick = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	if o.scheduleTick == nil {
		o.scheduleTick = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	if o.labelTick == nil {
		o.labelTick = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	s := &Server{cfg: cfg, now: o.now, opts: o, version: Version(), done: make(chan struct{}), metrics: newMetrics(), labelWake: make(chan struct{}, 1)}
	s.log = newLogger(logOut, o.now)
	if err := s.start(ctx, reg, getenv); err != nil {
		s.unwind()
		var se *StartError
		if errors.As(err, &se) {
			s.log.error("start_refused", map[string]any{"step": se.Step})
		}
		return nil, err
	}
	return s, nil
}

func (s *Server) defer_(f func()) { s.cleanups = append(s.cleanups, f) }

func (s *Server) unwind() {
	for i := len(s.cleanups) - 1; i >= 0; i-- {
		s.cleanups[i]()
	}
	s.cleanups = nil
}

func (s *Server) start(ctx context.Context, reg Registry, getenv func(string) string) error {
	cfg := &s.cfg
	// 1. The configuration.
	if err := cfg.Validate(); err != nil {
		return refuse(StepConfig, err.Error())
	}
	quotas, _ := cfg.QuotaValues()
	retention, _ := cfg.RetentionValues()
	embed, _ := cfg.Embedding()
	inFlight := cfg.MaxInFlight
	// 2. The secrets: the cursor keys, the issuer files, the connection string and the object store's keys.
	keys, err := readCursorKeys(cfg.CursorKeyFiles)
	if err != nil {
		return refuse(StepSecrets, err.Error())
	}
	dsn := getenv(StoreDSNEnv)
	if dsn == "" && s.opts.store == nil {
		return refuse(StepSecrets, StoreDSNEnv+" is not set")
	}
	var client *objects.S3
	if o := cfg.ObjectStore; o != nil {
		access, secret := getenv(objects.AccessKeyEnv), getenv(objects.SecretKeyEnv)
		if access == "" || secret == "" {
			return refuse(StepSecrets, objects.AccessKeyEnv+" and "+objects.SecretKeyEnv+" must both be set when object_store is configured")
		}
		region := o.Region
		if region == "" {
			region = "us-east-1"
		}
		client, err = objects.NewS3(objects.S3{Endpoint: o.Endpoint, Bucket: o.Bucket, Region: region, AccessKey: access, SecretKey: secret, CA: o.CAFile, LoopbackHTTP: o.LoopbackHTTP})
		if err != nil {
			return refuse(StepObjectStore, "the object_store section is refused (endpoint, bucket, region, ca_file or loopback_http; the client's own text is not shown)")
		}
		s.objects = client
		s.defer_(client.Close)
	}
	// The webhook of the scheduled reports (S16-A), and the endpoints of the tenants that have their own (S16-C): each signs with a secret of the
	// environment's.
	var hook *webhook.ByTenant
	if sc := cfg.Schedules; sc != nil && sc.Webhook != nil {
		endpoint := func(name, url string, timeout int, loopback bool) (*webhook.Webhook, error) {
			secret := getenv(name)
			if secret == "" {
				return nil, refuse(StepSecrets, name+" must be set: schedules.webhook has an endpoint that signs with it")
			}
			w, err := webhook.New(webhook.Config{URL: url, Secret: []byte(secret), Timeout: seconds(timeout), LoopbackHTTP: loopback, Transport: s.opts.webhookRT})
			if err != nil {
				return nil, refuse(StepSecrets, name+" must hold 32 to 1024 bytes (the secret is not shown)")
			}
			return w, nil
		}
		var fallback *webhook.Webhook
		if h := sc.Webhook; h.URL != "" {
			if fallback, err = endpoint(webhook.SecretEnv, h.URL, h.Timeout, h.LoopbackHTTP); err != nil {
				return err
			}
		}
		own := map[string]*webhook.Webhook{}
		for _, t := range sc.Webhook.Tenants {
			if own[t.Tenant], err = endpoint(t.SecretEnv, t.URL, t.Timeout, t.LoopbackHTTP); err != nil {
				return err
			}
		}
		if hook, err = webhook.NewByTenant(fallback, own); err != nil {
			return refuse(StepSecrets, "two endpoints of schedules.webhook sign with the same secret: each needs its own, or one receiver could sign as another's (the secrets are not shown)")
		}
	}
	// The email of the scheduled reports (S16-B): the owner's address is the bindings' in force (read when a run ends, through the verifier),
	// the schedule's name the store's, the password the environment's, with a username and never without one.
	var mail *email.Mailer
	if sc := cfg.Schedules; sc != nil && sc.Email != nil {
		password := getenv(email.PasswordEnv)
		switch {
		case sc.Email.Username != "" && password == "":
			return refuse(StepSecrets, email.PasswordEnv+" must be set when schedules.email.username is configured")
		case sc.Email.Username == "" && password != "":
			return refuse(StepSecrets, email.PasswordEnv+" is set but schedules.email names no username")
		}
		mail, err = email.New(sc.Email.Mailer(password, s.ownerEmails, s.scheduleName))
		if err != nil {
			return refuse(StepSecrets, email.PasswordEnv+" must hold 1 to 1024 bytes without control characters (the password is not shown)")
		}
	}
	// PHI, which prints the labels (L2): its key is the environment's. It is not asked anything here: a server starts while PHI is away.
	var printing *phi.Client
	if p := cfg.PHI; p != nil {
		if printing, err = openPHI(p, getenv); err != nil {
			return refuse(StepSecrets, err.Error())
		}
		s.defer_(printing.Close)
	}
	var tlsConfig *tls.Config
	if cfg.TLSCertFile != "" {
		if tlsConfig, err = loadTLS(cfg.TLSCertFile, cfg.TLSKeyFile, s.now()); err != nil {
			return refuse(StepSecrets, err.Error())
		}
		s.tls = true
	}
	// 3. The cursor ring, the issuer verifier, the adapters.
	verifier, files, err := newVerifier(cfg.Issuer, cfg.Connections)
	if err != nil {
		return refuse(StepIssuer, err.Error())
	}
	s.verifier, s.issuer = verifier, files
	s.startedAt = s.now().UTC()
	s.bindingsLoadedAt = s.startedAt
	// The console's browser sign-in (S15-A): the client's secret, when the client is confidential, is the environment's alone.
	var signIn *signin.Client
	if si := cfg.SignIn; si != nil {
		c := si.Client(getenv(signin.ClientSecretEnv))
		c.Outcome = func(outcome string) {
			if outcome == signin.OutcomeOK {
				s.log.info("sign_in", map[string]any{"outcome": outcome})
				return
			}
			s.log.warn("sign_in", map[string]any{"outcome": outcome})
		}
		if signIn, err = signin.New(c); err != nil {
			return refuse(StepSignIn, "the sign_in section is refused (the client secret in "+signin.ClientSecretEnv+" or ca_file; the value is not shown)")
		}
	}
	connections, closers, err := buildAdapters(cfg, reg, getenv)
	if err != nil {
		return refuse(StepAdapters, err.Error())
	}
	s.connections = connections
	s.defer_(func() { closeAll(closers) })
	// 4. The store.
	var objectStore r.ObjectStore
	if client != nil {
		objectStore = client
	}
	switch {
	case s.opts.store != nil:
		s.store = s.opts.store
	default:
		dbctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		store, err := postgres.OpenProduction(dbctx, postgres.ProductionConfig{DSN: dsn, InsecureTestOnly: s.opts.insecureStore, Workers: cfg.WorkerCount(), PoolMaxConns: cfg.Store.PoolMaxConns}, postgres.WithObjects(objectStore))
		cancel()
		if err != nil {
			return refuse(StepStore, storeFailure(err))
		}
		s.store = store
	}
	s.defer_(s.store.Close)
	ledger, err := s.store.LedgerVersion(ctx)
	if err != nil {
		return refuse(StepStore, "the ledger's version cannot be read")
	}
	// The direct sources (S31-A): each is given the platform it runs in, and its account is held to reading only.
	if err := s.connectDirect(ctx, verifier, cfg.Issuer.Issuer, quotas); err != nil {
		return refuse(StepAdapters, err.Error())
	}
	// 5. The object store: HEAD bucket.
	if client != nil {
		if err := objects.CheckAtStart(ctx, client); err != nil {
			return refuse(StepObjectStore, err.Error())
		}
	}
	// 6. The renderer and the private directories, as the demo opens them.
	formats := map[string]r.WorkbookWriter{}
	var renderer *pdf.Writer
	if p := cfg.PDF; p != nil {
		w, err := pdf.New(pdf.Config{Typst: p.Typst, TypstSHA256: p.SHA256, FontDir: p.Fonts})
		if err != nil {
			return refuse(StepPDF, "PDF export could not start: the pinned Typst binary, its SHA-256 or the font directory is refused (the renderer's own text is not shown)")
		}
		formats["pdf"], renderer = w, w
	}
	var assets *doctemplates.Assets
	var templates *doctemplates.Store
	var layoutStores []*layouts.Store
	var dashboardStore *dashboards.Store
	dirFail := func(field string) error {
		return refuse(StepDirectories, field+" cannot be opened (it must be a private directory, mode 0700, owned by the user the server runs as)")
	}
	if cfg.DesignStore == "database" {
		// S11-B: every design in the store, shared by every server on it; the four features are on (each needs nothing but the store).
		backend := func(name string) privatedocs.Backend {
			b, e := s.store.Designs(name)
			if e != nil {
				err = e
			}
			return b
		}
		layoutsB, dashboardsB, templatesB, backgroundsB, imagesB := backend("layouts"), backend("dashboards"), backend("templates"), backend("backgrounds"), backend("images")
		if err != nil {
			return refuse(StepDirectories, "the store does not keep designs")
		}
		if assets, err = doctemplates.OpenAssetsBackend(backgroundsB, imagesB); err != nil {
			return refuse(StepDirectories, "the backgrounds and images could not be opened in the store")
		}
		s.defer_(func() { assets.Close() })
		if renderer != nil {
			assets.Fits = renderer.BackgroundFits
			assets.Images.Fits = renderer.ImageFits
		}
		if templates, err = doctemplates.OpenBackend(templatesB); err != nil {
			return refuse(StepDirectories, "the templates could not be opened in the store")
		}
		s.defer_(func() { templates.Close() })
		st, err := layouts.OpenBackend(layoutsB)
		if err != nil {
			return refuse(StepDirectories, "the layouts could not be opened in the store")
		}
		s.defer_(func() { st.Close() })
		layoutStores = append(layoutStores, st)
		if dashboardStore, err = dashboards.OpenBackend(dashboardsB); err != nil {
			return refuse(StepDirectories, "the dashboards could not be opened in the store")
		}
		s.defer_(func() { dashboardStore.Close() })
	}
	if cfg.BackgroundDir != "" {
		if assets, err = doctemplates.OpenAssets(cfg.BackgroundDir); err != nil {
			return dirFail("background_directory")
		}
		s.defer_(func() { assets.Close() })
		if renderer != nil {
			assets.Fits = renderer.BackgroundFits
			assets.Images.Fits = renderer.ImageFits
		}
	}
	if cfg.TemplateDir != "" {
		if templates, err = doctemplates.Open(cfg.TemplateDir); err != nil {
			return dirFail("template_directory")
		}
		s.defer_(func() { templates.Close() })
	}
	var issuer r.Issuer
	var printer r.Printer
	if templates != nil && renderer != nil {
		v, err := issuance.New(templates, assets, renderer)
		if err != nil {
			return refuse(StepDirectories, "issuance could not be composed from the template and background directories")
		}
		issuer, printer = v, v
	}
	if cfg.LayoutDir != "" {
		st, err := layouts.Open(cfg.LayoutDir)
		if err != nil {
			return dirFail("layout_directory")
		}
		s.defer_(func() { st.Close() })
		layoutStores = append(layoutStores, st)
	}
	if cfg.DashboardDir != "" {
		if dashboardStore, err = dashboards.Open(cfg.DashboardDir); err != nil {
			return dirFail("dashboard_directory")
		}
		s.defer_(func() { dashboardStore.Close() })
	}
	// 7. The service and the handler.
	svc, err := r.NewService(r.Config{Repository: s.store, Connections: connections, CursorKeys: keys, Writer: xlsx.Writer{}, Formats: formats, Issuer: issuer, Printer: printer, Quotas: quotas, Retention: retention, Objects: objectStore,
		// Of two workers or more one is left for the small jobs (ADR 0033 decision 4).
		LargeJobs: max(cfg.WorkerCount()-1, 1)})
	if err != nil {
		return refuse(StepService, "the service refused the connections, the cursor ring, the quotas or the retention times")
	}
	s.svc = svc
	authenticate := verifier.Authenticate
	handler, err := httpapi.Handler(svc, authenticate, layoutStores...)
	if err != nil {
		return refuse(StepService, "the API could not be composed")
	}
	compose := func(h http.Handler, err error) error {
		if err != nil {
			return refuse(StepService, "the API could not be composed")
		}
		handler = h
		return nil
	}
	if dashboardStore != nil {
		if err := compose(httpapi.WithDashboards(handler, svc, authenticate, dashboardStore)); err != nil {
			return err
		}
	}
	if assets != nil {
		if err := compose(httpapi.WithDocumentAssets(handler, svc, authenticate, assets)); err != nil {
			return err
		}
	}
	var documents httpapi.DocumentRenderer
	if renderer != nil {
		documents = renderer
		if err := compose(httpapi.WithDocumentPreviews(handler, svc, authenticate, documents, assets)); err != nil {
			return err
		}
	}
	if templates != nil {
		if err := compose(httpapi.WithDocumentTemplates(handler, svc, authenticate, templates, documents, assets)); err != nil {
			return err
		}
	}
	// S28-A: the reports, of every deployment: they need nothing but the store.
	if err := compose(httpapi.WithReports(handler, svc, authenticate, s.store, templates)); err != nil {
		return err
	}
	// S32-A: the prints of a report's run, where there are templates and a renderer.
	if svc.CanPrint() {
		if err := compose(httpapi.WithPrints(handler, svc, authenticate, s.store, templates, assets, renderer, pdf.MaxPrintSize)); err != nil {
			return err
		}
	}
	// S31-B: the datasets of the products the platform reads itself, where there is one.
	if len(s.direct) > 0 {
		if err := compose(httpapi.WithDatasets(handler, svc, authenticate, s.store)); err != nil {
			return err
		}
	}
	if sc := cfg.Schedules; sc != nil {
		o := r.ScheduleOptions{Store: s.store, Resolve: verifier.Bound, Limit: sc.PerIdentity, Audit: s.store, Reports: reports.Scheduled{Store: s.store, Catalog: svc.Catalog}}
		// The deliverers the deployment configured, behind one fan-out (S16-B): the scheduler's one retry covers each, and each attempt is
		// reported for the log under the deliverer's word.
		var deliverers []delivery.Named
		if hook != nil {
			deliverers = append(deliverers, delivery.Named{Name: "webhook", Deliverer: hook})
			s.webhook = true
		}
		if mail != nil {
			deliverers = append(deliverers, delivery.Named{Name: "email", Deliverer: mail})
			s.email = true
		}
		if len(deliverers) > 0 {
			multi, err := delivery.NewMulti(s.attempts.record, deliverers...)
			if err != nil {
				return refuse(StepService, "the scheduled reports could not be composed")
			}
			o.Deliver = multi
		}
		if s.schedules, err = r.NewSchedules(svc, o); err != nil {
			return refuse(StepService, "the scheduled reports could not be composed")
		}
		if err := compose(httpapi.WithSchedules(handler, svc, authenticate, s.schedules)); err != nil {
			return err
		}
	}
	// L2: the labels, of every deployment: one without PHI says so and still shows what is there.
	parts := httpapi.LabelParts{Store: s.store, Wake: s.wakeLabels}
	if printing != nil {
		parts.PHI = printing
		if s.labels, err = labels.NewSender(s.store, printing); err != nil {
			return refuse(StepService, "the labels could not be composed")
		}
	}
	if err := compose(httpapi.WithLabels(handler, authenticate, parts)); err != nil {
		return err
	}
	label := cfg.Label()
	if cfg.AllowSimulator {
		label = "simulated:" + label
	}
	if !httpapi.ValidProfileLabel(label) {
		label = "simulated"
	}
	if err := compose(httpapi.WithProfile(handler, svc, authenticate, label, embed)); err != nil {
		return err
	}
	// S18-B: the administrator's read-only view of the configuration in force, inside the audit so that a refusal is recorded.
	if err := compose(httpapi.WithAdministration(handler, authenticate, s.adminView)); err != nil {
		return err
	}
	// S12-B: people's actions are recorded in the store (audit_events), and GET /audit reads them.
	handler = httpapi.WithAudit(handler, s.store)
	if signIn != nil {
		if err := compose(httpapi.WithSignIn(handler, signIn, authenticate)); err != nil {
			return err
		}
	}
	var gauge func() int64
	{
		h, g, err := httpapi.WithMaxInFlightGauge(handler, inFlight)
		if err != nil {
			return refuse(StepService, "the API could not be composed")
		}
		handler, gauge = h, g
	}
	s.inflight = gauge
	app, err := console.HandlerWithEmbedding(handler, embed)
	if err != nil {
		return refuse(StepService, "the console could not be composed")
	}
	top := http.NewServeMux()
	s.healthHandlers(top)
	top.Handle("/", app)
	class := httpapi.DataClassBusiness
	if cfg.AllowSimulator {
		class = httpapi.DataClassSimulator
	}
	classed, err := httpapi.WithDataClass(top, class)
	if err != nil {
		return refuse(StepService, "the handler could not be composed")
	}
	s.srv = &http.Server{
		Handler:           s.access(classed),
		ReadHeaderTimeout: orDefault(cfg.ReadHeaderTimeout, DefaultReadHeaderTimeout),
		ReadTimeout:       orDefault(cfg.ReadTimeout, DefaultReadTimeout),
		WriteTimeout:      orDefault(cfg.WriteTimeout, DefaultWriteTimeout),
		IdleTimeout:       orDefault(cfg.IdleTimeout, DefaultIdleTimeout),
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
		ErrorLog:          log.New(errorLogWriter{s.log}, "", 0),
	}
	if s.srv.MaxHeaderBytes == 0 {
		s.srv.MaxHeaderBytes = DefaultMaxHeaderBytes
	}
	if tlsConfig != nil {
		s.srv.TLSConfig = tlsConfig
	}
	// 8. The workers and the sweep.
	s.startWorkers()
	s.defer_(func() { s.loopCancel(); s.workers.Wait(); s.workCancel() })
	// 9. Listen.
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return refuse(StepListen, "the listen address cannot be bound")
	}
	s.listener = &notifyListener{Listener: listener, onClose: s.listenerClosed}
	// 10. The metrics listener (optional, loopback only): bound after the API's, closed by the drain's cleanups.
	if cfg.MetricsListen != "" {
		ml, err := net.Listen("tcp", cfg.MetricsListen)
		if err != nil {
			_ = s.listener.Close()
			return refuse(StepListen, "the metrics_listen address cannot be bound")
		}
		s.metricsListener = ml
		s.serveMetrics(ml)
	}
	s.logStart(ledger, len(keys), len(connections), len(embed.Integrations()) > 0)
	go s.serve(ctx)
	if h := s.opts.hooks; h != nil && h.Started != nil {
		h.Started <- s
	}
	return nil
}

func orDefault(v, def int) time.Duration {
	if v == 0 {
		v = def
	}
	return seconds(v)
}

// errorLogWriter turns the standard library's server log (a panic in a handler with its stack, a failed TLS handshake with the client's
// address) into one fixed event: what it prints can carry a client's address or the text of a panic, and neither belongs in the log.
type errorLogWriter struct{ l *logger }

func (w errorLogWriter) Write(p []byte) (int, error) {
	w.l.warn("http_server_error", nil)
	return len(p), nil
}

// storeFailure is what a refused store open says. The platform's own refusals name the rule and the remedy and carry nothing of the
// connection (a fixture database, TLS, a pool size, a schema behind the binary, the role check); any other error, a connection failure for one,
// may carry the host or the user and is reduced to a fixed text.
func storeFailure(err error) string {
	for _, own := range []error{r.ErrDenied, r.ErrIntegrity, r.ErrInvalid, r.ErrConflict} {
		if errors.Is(err, own) {
			return "the store was refused: " + err.Error()
		}
	}
	return "the store could not be opened (it did not answer; the driver's text is not shown because it may name the host or the user)"
}

func (s *Server) logStart(ledger, ring, connections int, embed bool) {
	c := &s.cfg
	s.log.info("start", map[string]any{
		"version":            s.version,
		"ledger":             ledger,
		"cursor_keys":        ring,
		"connections":        connections,
		"connections_sha256": connectionsDigest(c.Connections),
		"bindings":           len(s.issuer.bindings),
		"bindings_sha256":    s.issuer.digest,
		"trusted_kids":       s.verifier.KeyIDs(),
		"workers":            c.WorkerCount(),
		"tls":                s.tls,
		"object_store":       s.objects != nil,
		"pdf":                c.PDF != nil,
		"issuance":           s.svc.CanIssue(),
		"embedding":          embed,
		"design_store":       map[bool]string{true: "database", false: "directories"}[c.DesignStore == "database"],
		"sweep_seconds":      c.Retention.SweepInterval,
		"simulators":         c.AllowSimulator,
		"listen_port":        s.listener.Addr().(*net.TCPAddr).Port,
		"metrics":            s.metricsListener != nil,
		"sign_in":            c.SignIn != nil,
		"schedules":          s.schedules != nil,
		"webhook":            s.webhook,
		"webhook_tenants":    s.webhookTenants(),
		"email":              s.email,
		"phi":                s.labels != nil,
	})
}

// webhookTenants is how many tenants have a webhook endpoint of their own.
func (s *Server) webhookTenants() int {
	if sc := s.cfg.Schedules; sc != nil && sc.Webhook != nil {
		return len(sc.Webhook.Tenants)
	}
	return 0
}

// ownerEmails is where a run's owner is mailed (S16-B): the addresses of the bindings in force that name the identity, through the verifier,
// so that a reload changes them as it changes what a run acts as.
func (s *Server) ownerEmails(i r.Identity) []string { return s.verifier.Emails(i) }

// scheduleName is the name a mail calls a schedule by: the owner's own row, read as the owner.
func (s *Server) scheduleName(ctx context.Context, owner r.Identity, id string) (string, error) {
	v, err := s.store.Schedule(ctx, owner, id)
	if err != nil {
		return "", err
	}
	return v.Name, nil
}

// Addr is the address the server listens on.
func (s *Server) Addr() string { return s.listener.Addr().String() }

// TLS says whether the server speaks TLS.
func (s *Server) TLS() bool { return s.tls }

// Done is closed when the drain is over; Wait returns the result.
func (s *Server) Done() <-chan struct{} { return s.done }

// Wait blocks until the drain is over: nil for a clean drain, ErrDrainTimeout when shutdown_grace was used up.
func (s *Server) Wait() error { <-s.done; return s.result }

// Reload re-reads the issuer files (jwks_file and bindings_file) and replaces the verifier's configuration atomically: a valid change takes
// effect from the next authentication, a failing one leaves the previous configuration in force and returns a *ReloadError with its code. It
// is what SIGHUP does. Nothing else is reloaded: the cursor ring, the quotas, the connections and TLS need a restart.
func (s *Server) Reload() error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	if h := s.opts.hooks; h != nil && h.Reloaded != nil {
		defer func() {
			select {
			case h.Reloaded <- struct{}{}:
			default:
			}
		}()
	}
	files, code, err := readIssuerFiles(s.cfg.Issuer)
	if err != nil {
		s.log.warn("reload", map[string]any{"outcome": "refused", "code": code})
		s.metrics.reloaded(code)
		return &ReloadError{Code: code}
	}
	// The profile judges the files first (its refusals keep their code), then the bindings are held to the connections (ADR 0016).
	if _, err := accessjwt.New(issuerConfig(s.cfg.Issuer, files)); err != nil {
		s.log.warn("reload", map[string]any{"outcome": "refused", "code": CodeIssuerConfigRefused})
		s.metrics.reloaded(CodeIssuerConfigRefused)
		return &ReloadError{Code: CodeIssuerConfigRefused}
	}
	if unservedBindings(files.bindings, s.cfg.Connections) > 0 {
		s.log.warn("reload", map[string]any{"outcome": "refused", "code": CodeIssuerBindingUnserved})
		s.metrics.reloaded(CodeIssuerBindingUnserved)
		return &ReloadError{Code: CodeIssuerBindingUnserved}
	}
	if misplacedCompanies(files.bindings, s.cfg.Connections) > 0 {
		s.log.warn("reload", map[string]any{"outcome": "refused", "code": CodeIssuerBindingCompanies})
		s.metrics.reloaded(CodeIssuerBindingCompanies)
		return &ReloadError{Code: CodeIssuerBindingCompanies}
	}
	if err := s.verifier.Replace(issuerConfig(s.cfg.Issuer, files)); err != nil {
		s.log.warn("reload", map[string]any{"outcome": "refused", "code": CodeIssuerConfigRefused})
		s.metrics.reloaded(CodeIssuerConfigRefused)
		return &ReloadError{Code: CodeIssuerConfigRefused}
	}
	added, removed, changed := bindingChanges(s.issuer.bindings, files.bindings)
	s.issuer = files
	s.bindingsLoadedAt = s.now().UTC()
	s.log.info("reload", map[string]any{"outcome": "ok", "trusted_kids": s.verifier.KeyIDs(), "bindings": len(files.bindings), "bindings_sha256": files.digest,
		"bindings_added": added, "bindings_removed": removed, "bindings_changed": changed})
	s.metrics.reloaded("ok")
	return nil
}

// notifyListener tells the server when the drain has closed the listener.
type notifyListener struct {
	net.Listener
	once    sync.Once
	onClose func()
}

func (l *notifyListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(l.onClose)
	return err
}

func (s *Server) listenerClosed() {
	if h := s.opts.hooks; h != nil && h.ListenerClosed != nil {
		close(h.ListenerClosed)
	}
}
