# S31-A · A database the platform reads itself

2026-12-24. The first slice of milestone M2 (docs/ADR_0032_DIRECT_SOURCES.md, docs/ROADMAP.md). An operator gives the platform an account that can only read a
PostgreSQL database, writes the datasets in a file and each person's companies in the bindings, and the system's data can be queried, exported, scheduled and made
into reports. Nobody writes code, and there is no page for it yet (S31-B, S31-C). The ADR's five questions were still the product owner's (the first four answered on 2026-12-25, as recommended); this slice builds on the
recommended answers.

## What

| Part | Content |
|---|---|
| `adapters/direct` | The four calls of `reporting.Adapter` over a database: datasets, rights, one statement for a read, the frozen rows. It imports no driver. |
| `adapters/direct/pgsql` | PostgreSQL: the account's check, the relation as the database describes it, the one statement. |
| `adapters/direct.Definition` | A dataset over one relation: columns, types, scope column, business date, groups, filters, sorts. Everything wrong with it is said at once, by field and code. |
| Bindings | `companies`: per directly read product, a list of company ids or `["*"]`. |
| Migration 018 | `direct_reads`: a person's prepared reads, for at most 15 minutes, under row-level security. |
| `reporting-server check-connections` | Asks each database whether its account only reads, and whether each dataset fits the source as it is. |
| Data class | `direct-read`: 直连读取（口径与权限由报表平台配置） in the PDF's footer, in the workbook's `Metadata`, in the catalogue and the evidence. |

## Decisions of this slice

1. **The account is held to reading only by what it could do, not by what it was told.** Refused: a superuser; a role that makes roles or databases, or replicates; a
   member of a role that writes data, runs programs or writes files; an owner of, or a grant to write, any relation outside the system schemas, one column of one
   included, by itself or by a role it could become. It is asked at start and again every five minutes before a read. A right to *create* in a schema is not
   refused: PostgreSQL 14 and older give it to everyone in `public`, and it changes no row of the business. Every read also runs in a read-only transaction.
2. **An account that can write stops the start; a database that does not answer does not.** One system that is down must not take the others' reports away. The
   account is then asked before its first read.
3. **Only the operator's log says what is wrong with a source.** The reader gets the platform's codes (`INTEGRITY_FAILURE`, `AUTHORITY_UNAVAILABLE`); the log line
   `direct_read_failed` names the dataset, the column and a code. Neither has a value of the data or the database's own text.
4. **Nothing is rounded and nothing is guessed.** A number with more digits than the definition declares, a missing value in a column that was not declared so, a text
   over 4096 bytes, an infinite date: the whole read fails. Floating-point columns are refused as metrics, because their digits are not the source's. A time with a
   fraction of a second fails too, unless the column says `cut_fraction`; filters and groups then read the same second that is shown.
5. **The platform checks what comes back.** Each row's scope value is read with it and compared with the companies asked for, and each filter is applied again. A
   statement that is wrong gives an error and never another company's row.
6. **A read is kept in the platform's store for 14 minutes.** Every server empties what has expired once a minute; the sweep, which is the one that may delete,
   removes the empty rows. A person has at most 256 such reads, the oldest go first. A file or a scheduled result made from a read lives as ADR 0026 has it, and
   whether the person may still see it is asked of the bindings and datasets in force at every download.
7. **A binding must say the companies of a directly read product, and of no other.** The start, `check-config` and a reload refuse the file otherwise (at a reload:
   `ISSUER_BINDING_COMPANIES`), because a list that decides nothing would be read as one that does.
8. **Two bindings of one person give what both allow**, as they do for products (ADR 0018).
9. **A dataset without a business date can be asked for today only**, on its own calendar. A table that is updated in place cannot say what it held last month.
10. **A version of a dataset is what its definition says.** The reads made from a version whose definition was changed in the file are refused from then on. A change
    is a new version.

## Not in this slice

Definitions made in the platform (S31-B) and its page (S31-C). A second kind of database (S31-D), an API (S31-E), files (S31-F). Joins and formulas: a view, or the
operator's named query. More than 1000 rows or 1 MiB in one read (S29). Official issue (ADR 0032 decision 10). The console still names a dataset after its
columns, and its capabilities page still says 合同模拟器 whatever the connection is: both are S31-C's.

## Checked

On a real PostgreSQL 16, with an account of the test's own: over 500 filters compared with an independent expectation; exact totals; the order; groups; business dates
across a night the clocks go back; 14 ways an account could write; a view whose function would write; columns renamed, retyped, revoked; names that try to be SQL;
the bounds; no TLS; the platform's own protocol checker (`adapters/httpsource/conformance`) run against a direct source. The stores: one contract for memory and PostgreSQL,
under row-level security as the application role; the migration up and down. The server: a whole session on the shipped command's registry, a reload that narrows
a person, both refusals of a start, `check-config` and `check-connections`. docs/HISTORY.md says which runs.
