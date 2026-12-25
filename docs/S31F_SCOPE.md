# S31-F · Tables that people keep in the platform

2026-12-24. The sixth and last slice of milestone M2 (docs/ADR_0032_DIRECT_SOURCES.md decision 8, docs/ADR_0012_MANUAL_DATASETS.md, docs/ROADMAP.md). A budget, a target, a table that maps one code to another: no
system holds them, they are in somebody's spreadsheet. Here a person gives the platform the table, a second one confirms it, and from there on it is a source like a view: the same definitions, page, rights, frozen
read and refusals. Every result made from it says that it was entered by hand.

## What

| Part | Content |
|---|---|
| `adapters/direct/files.go` | What a file is: versions that hold every row and never change, one of them in force; its bounds; who may keep files. |
| `adapters/direct/files` | Reads a table out of text, exactly or with a list of what is wrong; compares two versions; the backend, which answers a query from the version in force through the evaluator of S31-C. |
| Migration 020 | `files`, `file_versions`, `file_releases`, the tenant's shared space's, with row-level security, and the audit's kind `file`. |
| `/data-sources/{p}/files…`, `/file-checks` | Ten operations (docs/API.md "Files kept in the platform"). |
| The datasets page | 人工维护的数据表: paste or choose a CSV, see what was read, save; another person compares and confirms; a dataset over it with one button. |
| The demo | `-files`, the product `manual-files-demo`. |

A connection is `{"adapter": "direct", "options": {"engine": "files"}}`: no address and no secret. No new dependency.

## Decisions of this slice

1. **The rows are in the platform's own database.** ADR 0012 decision 2 wanted a second one, because in the platform's store every row belonged to one person and expired. Since then it has shared spaces that do not expire (S11-A,
   S28, S31-B), with migrations, row-level security, roles and a backup, all of which a second database would need again. **This changes what the platform stores of business data and for how long, which is the product owner's to
   decide**; the question is in ADR 0012, and the owner answered it on 2026-12-25: yes.
2. **A version is the whole table, and is never changed.** No row is edited in place, so what a result was made from can be told: its watermark names the file and the version (`budget-2026@3`). The one change the database lets
   the platform make is to remove a version's rows.
3. **One version is in force, and never by the word of the one who saved it.** Confirming needs a second person, always: a connection cannot choose otherwise, as ADR 0012 decision 3 would have let it. Before the version is in force the published datasets are checked
   against it, so that a column that is gone is found by the one who confirms and not by a reader. An earlier version is confirmed again to go back.
4. **Only a modeler who may read everything keeps files** (`*` in the bindings). A table holds the rows of every company, and who saves, compares or confirms one sees them all. The other modelers see which files there are and their
   columns, and can define datasets. ADR 0012 decision 5's own four roles are not built.
5. **Nothing is guessed that could be read in two ways.** `1/2/2026`, `(5)`, `5%`, `¥5`, `#N/A` and `1.2E+15` are refused by row and column. Thousands separators are read, and said. A whole number of more than 15 digits is proposed as
   text, because it is more often an account than an amount. A last row that looks like a total is pointed out, because it would be counted twice.
6. **The totals are the check.** The answer to a paste is the number of rows and the exact sum of every column of numbers, to be held against the spreadsheet; for a new version also the rows that come and go against the one in force.
7. **Text, not workbooks.** Tabs, as every spreadsheet copies them, or CSV. An XLSX parser is a large piece of code on input from outside, for what copy and paste already does. A CSV that is not UTF-8 is read as GB18030 by the browser, which is what Excel
   writes here.
8. **What nobody keeps any longer can be removed.** A version that is not in force can be emptied, and a file that no published dataset uses can be deleted; that they were there, when, and by whom (a digest) stays. What was made from them lives as every result does.
9. **A table has no business date unless the modeler says so.** The month of a budget is something to filter by. Taken for the business date, the report for today would be empty.

## Not in this slice

Editing cells in the page. XLSX. Handing the table out again as a file. Adding rows to a version. A table larger than 10,000 rows, 200 columns or 4 MiB: that is a system's data. Files in a folder or a bucket that are picked up by themselves. An issue of
official documents from such data (ADR 0013, S08-D): it has no system that confirms a number, and ADR 0032 decision 10 rules it out for every direct source.

## Checked

The common suite of the direct sources on files. The reading of text by hand-written tables: separators, quotes, line ends, each type, and each refusal with its row, column and code and without the value. The store's contract in memory, on PostgreSQL, and as the application role under
row-level security: the bounds, two saves at once, a row changed by hand, and that a version can be emptied and not rewritten. The migration up and down. The routes: who may do what, the second person, a dataset that a version would break. The shipped server from paste to
result, on PostgreSQL. The page in jsdom and, as tasks F1 to F3 (docs/UX_BASELINE_S07.md), in the real browser in CI.
