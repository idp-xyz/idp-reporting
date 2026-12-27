package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/objects"
	"idp.local/reporting/storage/postgres"
)

// erase is the operator's deletion before the time (S33-A, docs/OPERATIONS.md "Erasing before the time"). It prints counts only, and it fails when
// something of the scope is left, so that a script does not take half an erasure for a whole one.
func erase(ctx context.Context, pool *pgxpool.Pool, scope postgres.EraseScope, objectStore *objects.Flags, batch int, dryRun, accepted bool, by string, out io.Writer) error {
	if scope.Tenant == "" || scope.Issuer == "" {
		return errors.New("erase needs --tenant and --issuer, as the bindings file has them")
	}
	if whole := scope.Subject == "" && scope.Integration == ""; whole != scope.WholeTenant {
		return errors.New("erase needs --subject (one person), --integration (one product) or both, or --whole-tenant and neither of them")
	}
	if batch <= 0 {
		return fmt.Errorf("--batch must be positive: %w", r.ErrInvalid)
	}
	if !dryRun && !accepted {
		return errors.New("what erase deletes cannot be brought back: look with --dry-run first, then give --accept-data-loss")
	}
	client, err := objectStore.Client(os.Getenv)
	if err != nil {
		return err
	}
	// The bucket is reached first, so that no row is deleted whose file then cannot be.
	var bucket r.ObjectStore
	if client != nil {
		if err = objects.CheckAtStart(ctx, client); err != nil {
			return err
		}
		bucket = client
	}
	var res postgres.EraseResult
	did, verb := "erased", "deleted"
	if dryRun {
		did, verb = "dry run, would erase", "would be deleted"
		if res, err = postgres.ErasableNow(ctx, pool, scope); err != nil {
			return err
		}
	} else {
		res, err = postgres.Erase(ctx, pool, scope, bucket, batch, by)
	}
	fmt.Fprintf(out, "%s: %d artifacts, %d snapshots, %d parts of large results, %d reads, %d job payloads reduced\n", did, res.Artifacts, res.Snapshots, res.Parts, res.DirectReads, res.Jobs)
	if res.Fills > 0 {
		fmt.Fprintf(out, "filled in: %d records of what people typed into templates %s\n", res.Fills, verb)
	}
	if res.Objects > 0 {
		fmt.Fprintf(out, "objects: %d files in the object store %s\n", res.Objects, verb)
		if bucket == nil {
			fmt.Fprintln(out, "objects: without the object store flags erase refuses to run")
		}
	}
	if err != nil {
		return fmt.Errorf("the erasure stopped part way (the counts are what it deleted; run it again): %w", err)
	}
	if res.IssuedKept > 0 {
		fmt.Fprintf(out, "kept: %d files of issued documents that are kept beyond their read (--issued-documents takes them too)\n", res.IssuedKept)
	}
	fmt.Fprintln(out, "not touched: issue records, the audit, designs, reports, schedules, datasets, uploaded files")
	if res.Complete() {
		return nil
	}
	fmt.Fprintf(out, "left: %d results; %d jobs of this scope are queued or running\n", res.Held, res.Unfinished)
	if dryRun {
		return nil
	}
	return errors.New("something of this scope is left: run erase again once its jobs have ended")
}
