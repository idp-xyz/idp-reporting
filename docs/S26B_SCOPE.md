# S26-B · A value may be absent

2026-12-24. The second slice of ADR 0028 (decision 1, docs/ADR_0028_CATALOGUE_SEMANTICS.md). S26-A made a value of a dataset a type of
its own, `reporting.Cell`, and refused every cell without a value. Now a column can declare that its value may be absent, and every
place S26-A listed has its rule instead of a refusal.

What a deployment sees of this slice:

- **nothing, until a source declares a nullable column.** A dataset that declares none has the catalogue entry, rows, digests and files it
  had: every golden file and fixture of the repository is untouched. A change of a column is a new dataset version (docs/API.md);
- no SQL migration and nothing to configure;
- **an order of rollout, once a source declares one.** A binary from before this slice refuses a catalogue with `nullable` in it (an
  unknown field) and a stored snapshot with a `null` in it. All replicas run this slice before a source publishes a nullable column, and a
  rollback after that needs the source to withdraw the version first; the snapshots already taken from it are not readable until the
  binary is back. Snapshots, files and issues of every other dataset are not concerned.

## What

B1 · **The declaration.** `Column.nullable` (optional, `true`), on a dimension or a metric of any type. A `null` is taken in such a column
and refused in every other as it was (`INTEGRITY_FAILURE`), by the one rule of `validCell`: at the adapter, in the service for every
page, in both stores for what a job publishes. The empty text of a `string` column is a value.

B2 · **The wire** (revision 1.4 of the source protocol, docs/SOURCE_HTTP_PROTOCOL.md). `protocol.PageResponse.Rows` and `.Totals` and
`protocol.Group.Key` hold cells. The strict decoder takes a `null` there and nowhere else. A source that declares nothing answers as it
did, and needs no change.

B3 · **The operators `null` and `not_null`.** They may be declared for a nullable column of any type and for no other, and carry the empty
text as their value. Every other operator, `ne` among them, matches only a cell that has a value. In a sort an absent value comes last
ascending and first descending. The core holds the two rules once (`reporting.MatchesFilter`, `reporting.CompareCells`); the simulators
and the checker use them.

B4 · **Sums.** Every sum the platform makes (a layout's subtotal, a group sum, a table's carry) leaves an absent value out, and has no value
when none of what it adds has one; it is never a zero then. A 1.x table's check of its rows against the total holds the same: the total
of rows that all lack a value is `null`, and a zero there is an integrity failure. A read without rows may say either.

B5 · **Groups.** The rows without a value in a group field are one group, another than the empty text's, for a layout's subtotals and for a
document. `POST /issues` takes a `null` in `group`, and the job, the intent, the record and the views carry it. A `null` key of a dimension
that is not nullable names no group (404). Whether a document is issued for the group without a customer is the source's decision.

B6 · **What is printed.** Nothing: an empty cell in the workbook, in the exact column too, in the PDF and in a document's table and fields. A
barcode without a value is refused as an empty one is (`NOT_COVERED`). The mark `blank` is allowed on a nullable column of any type and
matches an absent value and the empty text; no other relation matches an absent value.

B7 · **The console.** The panel offers 没有值 and 有值 where they are declared, without a control for a value. A cell without a value is an
empty cell whose title says 没有值, which the empty text does not have; the total card says 没有值. A bar chart lists the row without a
bar, a line breaks there, a pie names the rows that get no slice; none draws a zero. The mark editor offers 为空 on a nullable number.
The group without a value reads `customer.id 没有值`. An answer with a `null` in a column that is not nullable is not shown.

B8 · **The checker** (`reporting-source-check`). No new rule: R3 to F2 read cells. A filter `null` or `not_null` must answer all the rows
without or with a value; a row without a value under any other operator, an order that puts it elsewhere, and a sum that is a zero
where no row has a value each fail the rule that covers it.

## Not in this slice

- `datetime` and `aggregation` (S26-C); the onboarding guide, SECURITY_REVIEW and the notes in ADR 0003, 0004, 0023 and 0024 (S26-D).
- A nullable column in the demo's datasets. `contractsim.Sparse` is a third dataset for the tests; the demo does not serve it, since a
  changed column of the two it serves would be a new version of them and would change the baseline and the sample files.

## Evidence

- `reporting`: `TestANullIsAValueOfANullableColumnAlone`, `TestNullAndNotNullAreDeclaredForNullableColumns`,
  `TestAnAbsentValueMatchesNullAlone` (every operator of the set), `TestTheRowsWithoutAValueAreAGroup`.
- `adapters/httpsource/conformance`: `TestTheCheckerTakesAbsentValues`; `TestTheCheckerFindsWhatASourceGetsWrongAboutAbsentValues` (five
  wrong sources, each found by the rule that names it); `TestAbsentValuesTravelAsTheyAre` (the same rows, totals and orders behind the
  protocol as in process).
- `integration`: `absent_values_are_kept_as_they_are`, in memory and on PostgreSQL 16, in process and over HTTP; a group whose key holds a
  `null`, from the job to the record.
- `export/present`, `export/xlsx`, `export/pdf`, `doctemplates`: one test each of what is printed, summed and grouped, beside the tests of
  S26-A, which hold for a column that is not nullable and pass unchanged.
- The console: four DOM tests named S26-B, with the demo's receivables made nullable on the way to the console. The panel, the table with
  subtotals and the four board cards were also looked at in Chrome, on a throwaway build of the demo whose receivables have a row without a
  customer and an amount.
- Mutations: 14 changes that each break one rule of this slice, made one at a time in a copy of the tree; a test fails for each.
