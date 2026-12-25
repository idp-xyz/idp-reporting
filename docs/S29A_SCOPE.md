# S29-A · A result of more than a thousand rows

2026-12-24. The first slice of milestone M3 (docs/ADR_0033_LARGE_RESULTS.md, docs/ROADMAP.md). A detail report of a month does not fit in 1000 rows. A dataset may now say that a read of it has up to a million, and the platform
freezes such a read in parts, shows any page of it, and refuses it, by name, to everything that needs all the rows at once.

## What

| Part | Content |
|---|---|
| The protocol, revision 1.6 | A dataset may declare `max_rows` (1001..1000000); the platform then asks for pages of up to 1000 rows (docs/SOURCE_HTTP_PROTOCOL.md, docs/source-openapi.json). `reporting-source-check` holds such a dataset to it. |
| `reporting/parts.go` | A part: up to 1000 consecutive rows, compressed, with its number of rows and its SHA-256. The worker that reads page after page and stores part after part. |
| Migration 021 | `asset_parts`, with row-level security, and the `parts` count of the sweep. |
| `GET /snapshots/{id}/rows?from=N` | The page after the first N rows, beside the cursor. |
| `quotas.stored_rows` | How many rows one person holds in parts: 5,000,000 unless configured. |
| `RESULT_TOO_LARGE` (409) | What the PDF, dashboards, document previews, checks and issues answer to a large result. |
| The simulator | `contractsim.Lines`: as many lines as a test asks for, whose values can be worked out from their number. |

## Decisions of this slice

1. **A small answer stays small.** A read of a dataset with `max_rows` that ends within 1000 rows and 1 MiB becomes the snapshot it always was, and everything works on it.
2. **One way to a snapshot refuses a large one.** What takes rows as a list goes through it and cannot mistake a large result for an empty one. The pages and the workbook ask for parts.
3. **The digest of the snapshot covers the list of its parts**, so it stands for every value. A page is served from the one or two parts it lies in, each held to its digest first.
4. **A part has its own time.** Until the result is published it lives at most 15 minutes, so what a dead worker left goes with the next sweep; publishing gives the parts the time of the result, in the same transaction.
5. **Going forward renews the lease.** Storing a part does, fenced by the claim. A source that stops answering for 20 seconds loses the job, as before. One of a server's workers stays free for small jobs when there are two or more.
6. **A preview reads the first page** and has the totals of the whole read, and says that there are more rows.
7. **The quota is asked at admission and counts what is stored.** What running jobs will add is not known, so a person can end a little above it.

## Not in this slice

The workbook (S29-B), the sources the platform reads itself (S29-C), the page (S29-D). A second worker that takes over a half-made result. Sorting or filtering a frozen result: that is another question to the source.

## Checked

The source checker on a source that keeps to `max_rows` and on ones that do not. The worker on reads that are too long, end early, repeat a cursor, stall, or change their totals. The store's contract in memory, on PostgreSQL, and as the application role under
row-level security: a claim that was lost stores nothing, a part changed by hand is refused, a cancelled job stops. The migration up and down. The routes: any page by number and by cursor, and each refusal.
