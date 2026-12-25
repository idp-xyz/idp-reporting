# S33-A · Erasing results before their time (ADR 0026)

2026-12-25. A deployment that keeps results for days and years (ADR 0026) will be asked to delete one customer's data, or one person's, or everything that came from one product. Until now nothing could: a revocation stops every read at once and the data stays until its time. `reporting-migrate erase`
does it, and says what it did. It is the part of the admission to production that engineering can do (docs/ROADMAP.md).

What the platform stores and for how long is the product owner's to decide. The owner delegated the open decisions on 2026-12-24; the one question this slice adds stands in ADR 0026 (Q4) with the recommended answer, which is what was built. The owner answered it on 2026-12-25, as recommended.

## What

E1 · **Whose.** `--tenant` and `--issuer`, and of them `--subject` (one person), `--integration` (one product) or both. The whole tenant has to be said (`--whole-tenant`): leaving a name out is refused and does not mean everybody. A scope the store has never had a job or a result of is refused, so that a misspelt name is not
taken for an erasure of nothing.

E2 · **What goes.** The snapshots and the files with their parts and their objects, the rows the platform read itself, the parts no result came of; and every finished job loses its query and what it froze, as the sweep does it. Afterwards the platform answers as it does for a result whose time is over: `expired`, and 404 for the file.

E3 · **What stays.** The issue records. The files of issued documents that are kept beyond their read, unless `--issued-documents` is given. The audit, designs, reports, schedules, datasets and uploaded files, which are not results.

E4 · **Looking first.** `--dry-run` counts what would go and what would be left. Without it the command wants `--accept-data-loss`. It prints counts and never a name or an id.

E5 · **The record.** `erasures` (migration 024): who ran it, when, whose results, with or without the issued documents, and the counts. It is written before the first deletion, and each transaction that deletes adds its counts.

## Decisions of this slice

- **What an unfinished job uses is left**, as in a sweep, and the command then fails and says how many jobs there are. It is run again once they have ended. Failing a person's running job from outside would be a second way to end one.
- **The file goes before its row**, the other way round than in a sweep. A run that is cut short, or whose object store fails, leaves rows that say what is still to be deleted, and running it again finishes. An object nothing names would wait a day or two for a reconciliation, which is long for something that was promised to be gone.
  Until the run is repeated such a row is what `verify-objects` reports as missing.
- **An issued document that lives only as long as its read goes with its snapshot.** It can be opened through the snapshot alone, for minutes; keeping it would leave a file nobody can open.
- **The right is not the command's to take.** Whoever may still ask the product makes new results. The order is in docs/OPERATIONS.md: the right first, which stops the schedules too, then this.
- **The record names the person.** It has to say whose data went, and it is all that remains to prove it. Only the worker scope sees it (row-level security); nothing of the platform shows it.
- **The sweep role runs it.** It is the role that deletes already. It gets INSERT and UPDATE on the record, and nothing else.

## Not in this slice

- A button. It is an operator's act with the store's credentials.
- Backups, replicas and versions of a bucket: docs/OPERATIONS.md says what the operator does about them, a restore included.
- The tables people gave the platform (S31-F): whoever may change one removes its rows on its page.
- A legal hold, and deleting issue records or the audit.

## Checked

- On PostgreSQL (`TestDurablePostgresContract/erasures`), with five owners that differ in one name each: a person at a product, a person, a product, a tenant, with and without the issued documents, in batches of 1, 2 and 500. What each owner has left is written down as numbers, the dry run gives the same counts, a second run finds nothing, the record says it all.
- A queued and a running job; an object store that fails at the first and at the second file, and the run after it; no object store given; a row that names another person's file; every scope that is refused.
- Through the service: what a person sees of a query, an export and an issue afterwards, that a kept issued document is served without its snapshot and is gone once it is taken too, and that the same person's next query has a result.
- Who may: the sweep role and nobody without the record; the server's role is refused, and sees the record in the worker scope alone (`TestPostgresMigrations`). Migration 024 up, refused down, accepted down and up again, against `integration/testdata/catalog_024.txt`.
- The command, with a real S3-compatible object store: what it prints, how it ends, that it repeats no name (`TestMigrateCommand`).
