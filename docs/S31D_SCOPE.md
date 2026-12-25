# S31-D · A second database: MySQL

2026-12-24. The fourth slice of milestone M2 (docs/ADR_0032_DIRECT_SOURCES.md decision 8, docs/ROADMAP.md). A connection whose `engine` is `mysql` is read as one of PostgreSQL is: the same options,
definitions, page, rights and refusals. Which database the first real systems run on is question 5 of the ADR and only the product owner knows; engineering took MySQL because it is the most
common one after PostgreSQL where such systems run. MySQL 8.0 or later, tested on 8.4. MariaDB is another database by now and is not supported.

## What

| Part | Content |
|---|---|
| `adapters/direct/mysql` | The backend: the account's rule, the catalogue, the statement, the clocks. |
| `adapters/direct/directtest` | The suite that every backend passes, taken out of PostgreSQL's tests: more than 500 filters against expected rows worked out by hand, totals, order, scopes, groups, the business date, the company directory, the checker of the source protocol, and the same rows held in memory. |
| The registry | `server.DirectEngines` and the demo's `-direct FILE` know both. |
| CI | A MySQL service beside PostgreSQL in the job of the databases. |

One new dependency, `github.com/go-sql-driver/mysql` 1.11.0 (MPL-2.0, unmodified, which asks nothing of the platform's own files), with `filippo.io/edwards25519` (BSD-3-Clause) under it.

## Decisions of this slice

1. **The account may read and nothing else, by a list of what is allowed.** `SHOW GRANTS` is read with all roles active, and any privilege but `SELECT`, `SHOW VIEW` and `SHOW DATABASES` refuses
   the account, `EXECUTE` too: a procedure writes with the rights of who made it. A privilege that a later MySQL invents is refused by default.
2. **The session is made anew for every read**: the quoting, the backslash, UTC, one consistent and read-only state, the time limits, the roles, the database. MySQL keeps a connection's rights on a
   database from when it was entered, so it is entered each time.
3. **Bytes decide what is equal.** A collation holds "a" and "A", or "ab" and "ab ", for one text; a person's company and a group of a report do not. The column's own comparison comes first, in the
   column's character set, so that its index is used; the bytes of the UTF-8 are the whole truth.
4. **Clocks are worked out by the platform.** MySQL needs time zone tables for it that are often not loaded, and answers the input itself where they end. What a query asks of instants becomes ranges
   of the column as it is; the instants are made from what was read, by the rule both databases and `direct.Tables` now share: of an hour shown twice the second, a skipped one by the clock before.
5. **A value that MySQL made up fails the read.** PostgreSQL fails on a text that is no number; MySQL takes it for 0 and warns. The warnings of a read are read, and those that mean another value than the
   data's are a failure of the statement. A division by 0 is no value in MySQL, by its definition and without a doubt, and stays that.
6. **`tinyint(1)` is a yes or no**, as `BOOLEAN` makes it and as other tools read it. Any value but 0 and 1 does not fit.

## Not in this slice

MariaDB, SQL Server, Oracle: one package each on the same suite, when a real system needs it. A definition moved from one engine to another. An API (S31-E), files (S31-F).

## Checked

The suite on MySQL 8.4 and PostgreSQL 16. Of MySQL alone: thirteen ways an account could write; columns of latin1, gbk, utf8mb3 and two collations, with texts they do not have; what the server makes up; names and values with
every quote and a backslash; a thousand and one rows, a mebibyte, a statement out of its time and a reader who goes away; a certificate that is not known. The wall times of eight zones, 100000 and more each, against the
instants they stand for, around their changes and at the end of leap years. The shipped server and `check-connections` on both databases.
