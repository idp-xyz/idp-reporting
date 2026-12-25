// reporting-migrate is the operator's schema tool for the platform store (S04-A): status, plan,
// up, down, roles and init-profile on the store named by REPORTING_STORE_DSN, the retention
// sweep (S04-B) and the deletion before the time (S33-A). It never runs inside the server and never touches a source product database.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/objects"
	"idp.local/reporting/storage/postgres"
	"io"
	"os"
	"os/signal"
	"os/user"
	"strings"
	"syscall"
	"time"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "reporting-migrate:", err)
		os.Exit(1)
	}
}

func usage() error {
	return errors.New(`usage: reporting-migrate <status|plan [--to N]|up [--to N]|down --to N [--accept-data-loss]|roles --migrator-role NAME --app-role NAME [--sweep-role NAME]|init-profile <production|contract-simulator-only>|sweep [--grace D] [--batch N] [--dry-run] [--object-store-endpoint URL --object-store-bucket NAME [--object-store-region R] [--object-store-ca FILE] [--object-store-loopback-http] [--reconcile-every D]]|verify-objects [--deep] [--ids] --object-store-endpoint URL --object-store-bucket NAME [...as for sweep]|erase --tenant T --issuer URL <[--subject S] [--integration I]|--whole-tenant> [--issued-documents] <--dry-run|--accept-data-loss> [--batch N] [...the object store flags as for sweep]>
the store is REPORTING_STORE_DSN; up/down/roles/init-profile run as the migrator role (or an owner); sweep runs as the sweep role or the migrator;
sweep deletes the objects of the artifacts it deletes when the object store flags are given (the keys are in
REPORTING_OBJECT_STORE_ACCESS_KEY and REPORTING_OBJECT_STORE_SECRET_KEY, never flags), and reconciles the bucket unless the ledger says a
reconciliation within --reconcile-every (default 23h; 0 reconciles at every sweep) left nothing behind; without the flags it deletes rows only;
import-designs --issuer URL --bindings FILE [--layout-directory D] [--dashboard-directory D] [--template-directory D] [--background-directory D] [--replace]
copies the designs of the bound identities from the server's private directories into the store (design_store database, S11-C), the server stopped;
erase deletes a tenant's stored results before their time, or one person's or one product's of them, and records it (S33-A); it runs as the
sweep role or the migrator, keeps the issue records, and the files of issued documents unless --issued-documents is given;
verify-objects only reads (it needs the object store flags and prints counts; --deep reads every object, --ids also prints the artifact ids that fail)`)
}

func run(args []string, out io.Writer) error {
	if len(args) < 1 {
		return usage()
	}
	// The keys of the object store are the environment's alone (S04-E): a flag for either is refused before anything is read or opened.
	if err := objects.RefuseCredentialFlags(args[1:]); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dsn := os.Getenv("REPORTING_STORE_DSN")
	if dsn == "" {
		return errors.New("set REPORTING_STORE_DSN")
	}
	cfg, err := postgres.ParseDSN(dsn)
	if err != nil {
		return fmt.Errorf("REPORTING_STORE_DSN: %w", err)
	}
	cfg.MaxConns = 2
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	by := "reporting-migrate"
	if u, err := user.Current(); err == nil && u.Username != "" {
		by += ":" + u.Username
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(out)
	to := fs.Int("to", 0, "target version (up: 0 means the latest)")
	accept := fs.Bool("accept-data-loss", false, "down: discard the rows a step cannot keep; erase: delete what cannot be brought back")
	migrator := fs.String("migrator-role", "", "roles: the role that owns the schema and runs migrations")
	app := fs.String("app-role", "", "roles: the role the server connects as")
	sweeper := fs.String("sweep-role", "", "roles: optional third role that runs the retention sweep (the only one that deletes; the application role never does)")
	grace := fs.Duration("grace", r.DefaultSweepGrace, "sweep: how long after its expiry an artifact or a snapshot is kept")
	runDays := fs.Int("run-retention-days", int(r.DefaultRunRetention/(24*time.Hour)), "sweep: how many days a run of a scheduled report is kept after it ended (7 to 3650); the newest run of a schedule that is not deleted always stays")
	batch := fs.Int("batch", r.DefaultSweepBatch, "sweep, erase: rows per transaction")
	dryRun := fs.Bool("dry-run", false, "sweep, erase: count what would be deleted, delete nothing")
	reconcileEvery := fs.Duration("reconcile-every", r.DefaultReconcileInterval, "sweep, with the object store flags: how long a reconciliation that left nothing behind settles the bucket for; until then, and unless a sweep leaves objects, the bucket is not listed again (0: reconcile at every sweep; at most 720h)")
	deep := fs.Bool("deep", false, "verify-objects: read every object once and compare its length and SHA-256 with the row's (slow)")
	ids := fs.Bool("ids", false, "verify-objects: also print the artifact ids of the missing, mismatched and invalid rows (identifiers on stdout)")
	objectStore := objects.Register(fs)
	importIssuer := fs.String("issuer", "", "import-designs, erase: the https issuer of the bindings (issuer.issuer of the server's configuration)")
	importBindings := fs.String("bindings", "", "import-designs: the server's issuer.bindings_file (the identities whose designs are imported)")
	importDirs := map[string]*string{
		"layouts":     fs.String("layout-directory", "", "import-designs: the server's layout_directory"),
		"dashboards":  fs.String("dashboard-directory", "", "import-designs: the server's dashboard_directory"),
		"templates":   fs.String("template-directory", "", "import-designs: the server's template_directory"),
		"backgrounds": fs.String("background-directory", "", "import-designs: the server's background_directory (its images/ too)"),
	}
	importReplace := fs.Bool("replace", false, "import-designs: overwrite a document already in the store")
	eraseTenant := fs.String("tenant", "", "erase: the tenant whose results are deleted, as the bindings file has it")
	eraseSubject := fs.String("subject", "", "erase: only the results of this person, as the bindings file has it")
	eraseIntegration := fs.String("integration", "", "erase: only the results of this product (the integration of its connection)")
	eraseWhole := fs.Bool("whole-tenant", false, "erase: the results of everybody of the tenant, from every product")
	eraseIssued := fs.Bool("issued-documents", false, "erase: the files of issued documents too, which nobody can make again; their records stay")
	timeout := fs.Duration("timeout", 5*time.Minute, "the whole run's time limit (002 rewrites every row; size it for the store)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *timeout <= 0 {
		return errors.New("--timeout must be positive")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	switch args[0] {
	case "status":
		st, err := postgres.Status(ctx, pool)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "embedded: %d steps (latest %03d)\n", len(st.Known), st.Latest())
		for _, a := range st.Applied {
			when := "-"
			if !a.AppliedAt.IsZero() {
				when = a.AppliedAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(out, "applied:  %03d %-24s %s by %s (%.12s)\n", a.Version, a.Name, when, a.AppliedBy, a.Checksum)
		}
		if st.Legacy {
			fmt.Fprintln(out, "ledger:   none; the profile's version was taken as applied (legacy); up will record it")
		}
		for _, v := range st.Pending {
			fmt.Fprintf(out, "pending:  %03d %s\n", v, st.Known[v-1].Name)
		}
		for _, p := range st.Problems {
			fmt.Fprintf(out, "problem:  %s\n", p)
		}
		if problems, err := postgres.RoleProblems(ctx, pool); err == nil {
			if len(problems) == 0 {
				fmt.Fprintln(out, "role:     the connected role satisfies the application role's rules")
			} else {
				fmt.Fprintf(out, "role:     the connected role is not the application role (%d rules unmet; expected for the migrator, the server must connect as the application role): %s\n", len(problems), strings.Join(problems, "; "))
			}
		}
		if problems, err := postgres.SweeperProblems(ctx, pool); err == nil {
			if len(problems) == 0 {
				fmt.Fprintln(out, "sweeper:  the connected role satisfies the sweep role's rules")
			} else {
				fmt.Fprintf(out, "sweeper:  the connected role is not the sweep role (%d rules unmet; expected unless this is the role that runs the sweep): %s\n", len(problems), strings.Join(problems, "; "))
			}
		}
		if len(st.Problems) > 0 {
			return r.ErrIntegrity
		}
		return nil
	case "plan":
		st, err := postgres.Status(ctx, pool)
		if err != nil {
			return err
		}
		target := *to
		dir := postgres.Either
		if target == 0 && !isFlagSet(fs, "to") {
			target = st.Latest()
		}
		steps, err := postgres.Plan(st, target, dir)
		if err != nil {
			return err
		}
		if len(steps) == 0 {
			fmt.Fprintf(out, "nothing to do: at version %03d\n", st.Current())
		}
		for _, s := range steps {
			fmt.Fprintln(out, s)
		}
		return nil
	case "up":
		if err := postgres.Up(ctx, pool, *to, by); err != nil {
			return err
		}
		st, err := postgres.Status(ctx, pool)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "at version %03d\n", st.Current())
		return nil
	case "down":
		if !isFlagSet(fs, "to") {
			return errors.New("down needs an explicit --to N")
		}
		if err := postgres.Down(ctx, pool, *to, by, *accept); err != nil {
			return err
		}
		st, err := postgres.Status(ctx, pool)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "at version %03d\n", st.Current())
		return nil
	case "roles":
		if *migrator == "" || *app == "" {
			return errors.New("roles needs --migrator-role and --app-role (lowercase letters, digits and _, at most 63 characters, different)")
		}
		if *sweeper != "" {
			// Refused before anything is granted: the sweep role is a third role.
			if !postgres.ValidRole(*sweeper) || *sweeper == *migrator || *sweeper == *app {
				return fmt.Errorf("--sweep-role must be a lowercase role name (letters, digits and _, at most 63 characters) different from the others: %w", r.ErrInvalid)
			}
		}
		if err := postgres.Grants(ctx, pool, *migrator, *app); err != nil {
			return err
		}
		fmt.Fprintf(out, "schema and tables owned by %s; %s may read every table and write the data tables\n", *migrator, *app)
		if *sweeper != "" {
			if err := postgres.GrantSweeper(ctx, pool, *migrator, *app, *sweeper); err != nil {
				return err
			}
			fmt.Fprintf(out, "%s may read every table, delete expired assets and old runs of scheduled reports, reduce finished jobs and write the sweeps ledger and the record of erasures, nothing else\n", *sweeper)
		}
		return nil
	case "sweep":
		// The grace is a retention period: zero or negative is an operator's slip, never "no grace", so it is refused here (the service
		// would read zero as the default).
		if *grace <= 0 || *batch <= 0 {
			return fmt.Errorf("--grace and --batch must be positive: %w", r.ErrInvalid)
		}
		// As a number of days, before it becomes a duration: one too large for a duration must not wrap around to a short retention.
		if day := 24 * time.Hour; *runDays < int(r.MinRunRetention/day) || *runDays > int(r.MaxRunRetention/day) {
			return fmt.Errorf("--run-retention-days must be between %d and %d: %w", int(r.MinRunRetention/day), int(r.MaxRunRetention/day), r.ErrInvalid)
		}
		// The reconciliation cannot be put off for good: it is what removes a file whose row is gone.
		if *reconcileEvery < 0 || *reconcileEvery > r.MaxReconcileInterval {
			return fmt.Errorf("--reconcile-every must be 0 (at every sweep) up to %s: %w", r.MaxReconcileInterval, r.ErrInvalid)
		}
		// With the object store flags the sweep also deletes the files of the artifacts it deletes and, when it is due, reconciles the
		// bucket; the bucket is reached first, so that a sweep never deletes rows whose files it was asked to delete and then cannot.
		client, err := objectStore.Client(os.Getenv)
		if err != nil {
			return err
		}
		var bucket r.ObjectStore
		if client != nil {
			if err = objects.CheckAtStart(ctx, client); err != nil {
				return err
			}
			bucket = client
		}
		res, err := postgres.SweepWithObjects(ctx, pool, r.SweepOptions{Grace: *grace, Batch: *batch, DryRun: *dryRun, Reconcile: *reconcileEvery, RunRetention: time.Duration(*runDays) * 24 * time.Hour}, bucket, nil)
		prefix := "swept"
		if res.DryRun {
			prefix = "dry run, would sweep"
		}
		// Counts only, also for a sweep that stopped part way: they are what it did.
		fmt.Fprintf(out, "%s: %d artifacts, %d snapshots, %d job payloads reduced (grace %s, batch %d, %d transactions)\n", prefix, res.Artifacts, res.Snapshots, res.Jobs, *grace, *batch, res.Batches)
		verb := "deleted"
		if res.DryRun {
			verb = "would be deleted"
		}
		if res.DirectReads > 0 {
			fmt.Fprintf(out, "direct reads: %d expired %s\n", res.DirectReads, verb)
		}
		if res.Parts > 0 {
			fmt.Fprintf(out, "large results: %d expired parts %s\n", res.Parts, verb)
		}
		if res.Runs > 0 || res.Schedules > 0 {
			fmt.Fprintf(out, "scheduled reports: %d runs that ended more than %d days ago and %d deleted schedules %s\n", res.Runs, *runDays, res.Schedules, verb)
		}
		switch {
		case bucket == nil:
			// The ledger records the files this sweep left, and the next sweep that has the flags then reconciles; when it left none, an
			// orphan waits for the bucket to be due, as with the flags.
			fmt.Fprintf(out, "objects: no object store configured, rows only; the files of %d deleted artifacts that were in an object store wait for a reconciliation, which the next sweep with the object store flags does when there are any (--reconcile-every 0 with the flags reconciles in any case)\n", res.ObjectsLeft)
		case res.Reconciled:
			fmt.Fprintf(out, "objects: %d %s, %d orphans %s, %d left for the next reconciliation\n", res.Objects, verb, res.Orphans, verb, res.ObjectsLeft)
		case err == nil:
			// Not reconciled, and not because it failed: by the ledger the bucket is settled. No orphan was looked for, which is not the
			// same as none being there, so the line does not count any.
			fmt.Fprintf(out, "objects: %d %s, %d left for the next reconciliation; the bucket was not reconciled: its last reconciliation left nothing behind and is within the last %s (--reconcile-every 0 reconciles now)\n", res.Objects, verb, res.ObjectsLeft, *reconcileEvery)
		default:
			// The sweep failed, before the reconciliation or in the middle of its listing: the orphans are those it had deleted by then,
			// and the next sweep reconciles.
			fmt.Fprintf(out, "objects: %d %s, %d orphans %s, %d left for the next reconciliation; the sweep failed before the bucket was reconciled to the end of its listing\n", res.Objects, verb, res.Orphans, verb, res.ObjectsLeft)
		}
		return err
	case "erase":
		scope := postgres.EraseScope{Tenant: *eraseTenant, Issuer: *importIssuer, Subject: *eraseSubject, Integration: *eraseIntegration, WholeTenant: *eraseWhole, Issued: *eraseIssued}
		return erase(ctx, pool, scope, objectStore, *batch, *dryRun, *accept, by, out)
	case "verify-objects":
		// Read-only (S04-F): the rows against the bucket after a restore. Without the object store there is nothing to compare, so it refuses.
		client, err := objectStore.Client(os.Getenv)
		if err != nil {
			return err
		}
		if client == nil {
			return fmt.Errorf("verify-objects compares the artifact rows with an object store: give --object-store-endpoint and --object-store-bucket (the keys are in the environment): %w", r.ErrInvalid)
		}
		if err = objects.CheckAtStart(ctx, client); err != nil {
			return err
		}
		res, err := postgres.VerifyObjects(ctx, pool, client, *deep)
		if err != nil {
			return err
		}
		// Counts only; the ids of the rows that fail only when asked for.
		fmt.Fprintf(out, "rows:       %d artifact rows name an object\n", res.Rows)
		fmt.Fprintf(out, "objects:    %d under %s\n", res.Objects, r.ObjectPrefix)
		fmt.Fprintf(out, "missing:    %d rows whose object is absent\n", res.Missing)
		fmt.Fprintf(out, "orphans:    %d objects no row names (informational; the sweep's reconciliation removes them after the grace)\n", res.Orphans)
		fmt.Fprintf(out, "invalid:    %d rows that do not say where their file is, or fail their digest\n", res.Invalid)
		if res.Deep {
			fmt.Fprintf(out, "mismatched: %d objects whose length or SHA-256 is not the row's\n", res.Mismatched)
		} else {
			fmt.Fprintln(out, "mismatched: not checked (presence only; --deep reads every object)")
		}
		if *ids {
			for _, g := range []struct {
				name string
				n    int
				ids  []string
			}{{"missing", res.Missing, res.MissingIDs}, {"mismatched", res.Mismatched, res.MismatchedIDs}, {"invalid", res.Invalid, res.InvalidIDs}} {
				for _, id := range g.ids {
					fmt.Fprintf(out, "%s id: %s\n", g.name, id)
				}
				if len(g.ids) < g.n {
					fmt.Fprintf(out, "%s ids: the list is cut at %d of %d\n", g.name, len(g.ids), g.n)
				}
			}
		}
		if res.Failed() {
			return fmt.Errorf("verify-objects: %d missing, %d mismatched, %d invalid: %w", res.Missing, res.Mismatched, res.Invalid, r.ErrIntegrity)
		}
		return nil
	case "import-designs":
		o := importOptions{issuer: *importIssuer, bindings: *importBindings, dirs: map[string]string{}, replace: *importReplace}
		for store, dir := range importDirs {
			if *dir != "" {
				o.dirs[store] = *dir
			}
		}
		return importDesigns(ctx, pool, o, out)
	case "init-profile":
		if fs.NArg() != 1 || (fs.Arg(0) != postgres.ProfileProduction && fs.Arg(0) != postgres.ProfileFixture) {
			return fmt.Errorf("init-profile takes %s or %s", postgres.ProfileProduction, postgres.ProfileFixture)
		}
		if err := postgres.InitProfile(ctx, pool, fs.Arg(0)); err != nil {
			return err
		}
		fmt.Fprintf(out, "profile %s\n", fs.Arg(0))
		return nil
	}
	return usage()
}

func isFlagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}
