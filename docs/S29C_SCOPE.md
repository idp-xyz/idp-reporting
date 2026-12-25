# S29-C · Large reads of the sources the platform reads itself

2026-12-24. The third slice of milestone M3 (docs/ADR_0033_LARGE_RESULTS.md decision 10, docs/ADR_0032_DIRECT_SOURCES.md). A dataset over a view may have up to 100,000 rows in one read.

## What

| Part | Content |
|---|---|
| `max_rows` in the definition of a dataset | 1001..100000, and rows times columns at most 2,000,000 (`INVALID_MAX_ROWS`). |
| `adapters/direct` | The read is made in one statement, checked, ordered and added up as a small one is, and kept in parts of up to 1000 rows. |
| `direct_reads`, `asset_parts` (`kind` `read`) | Where the read is frozen, for at most 15 minutes. |
| `LARGE_READS_BUSY` | Two such reads of a connection are being made on this server, and a third waited five seconds. |

## Decisions of this slice

1. **A tenth of what a source of the protocol may have.** The platform puts the rows into its own order, holds them to the definition and adds them up in memory. 100,000 rows of four columns take a quarter of a second and 52 MB on the machine of docs/CAPACITY.md, without the
   database. A system with more rows implements the protocol.
2. **At most 64 MiB of text**, whatever the number of rows, and two reads at once: a server's memory is bounded by the configuration and not by who asks.
3. **It is made in the request that asks**, as a small read is, and has the time of a statement (`statement_timeout`).
4. **It counts toward `stored_rows`.** The same rows can count twice for a while: as the read and as the result made from it.
5. **An API and a kept table keep their own bounds**: an answer of 8 MiB, 10,000 rows. `max_rows` can be set for them and cannot raise those.

Found on the way: the company list of a connection was read without a bound on its bytes, which the new bound turned into a refusal. It now has the bound of a small result.

## Not in this slice

Reading a database in several statements or with a cursor. Grouping in the platform (M5).

## Checked

The common suite of the direct sources has a large dataset, on PostgreSQL, MySQL, an API and kept tables: every row, the order and the totals, against values the test works out. The quota, the two places, a part changed by hand. The store's contract for parts of a read in memory, on
PostgreSQL and under row-level security.
