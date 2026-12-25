# S26-C · Instants, and which metrics are sums

2026-12-24. The third slice of ADR 0028 (decisions 2 and 3, docs/ADR_0028_CATALOGUE_SEMANTICS.md). A dataset could say a day and nothing
finer, and nothing said what adding a metric means, so the platform added every number it met: a unit price, a rate, the hours of a
transit. Now a column can hold instants, and a metric is added only where its source says that it may be.

What a deployment sees of this slice:

- **a metric whose source declares nothing is no longer added.** Its subtotals, its group sums, its carried sums and its pies are gone until
  the source declares `aggregation: "sum"`; its own total is shown as before. That is the owner's answer to Q3 of the ADR. The simulated
  datasets declare, so the demo's receivables and shipments behave as they did, file for file;
- a template with a group sum of such a metric, or a board with a pie of one, that was saved before this slice still opens. It is refused,
  with the reason, when it is saved or published again, and where the document would be bound;
- no SQL migration and nothing to configure;
- **an order of rollout.** A binary from before this slice refuses a catalogue with `datetime` or `aggregation` in it, and a snapshot taken
  from one. All replicas run this slice before a source declares either; a rollback after that leaves those snapshots unreadable until
  the binary is back. The demo's own two datasets now declare, so this holds for a demo's stored snapshots too.

## What

C1 · **The type `datetime`.** The text is `YYYY-MM-DDTHH:MM:SSZ`: UTC, whole seconds, twenty characters, years 0001 to 9999
(`reporting.ParseInstant`). It is compared, grouped, digested and stored as that text. Filters and sorts take it as they take `date`. A
dataset with such a column must name its timezone: `""` and `Local`, which mean the machine's own, are an integrity failure.

C2 · **Showing one** (`reporting.Clock`, and the same in `console/assets/present.js`). To the second, to the minute or as the day, in the
dataset's timezone. A local time that the zone's clocks show twice, when they are set back, is followed by its offset from UTC
(`2026-10-25 02:30:00+01:00`), so that two instants are never shown as one time; as a day it needs none.

C3 · **Saying the zone.** The header of a column of instants names it (`签收时间（Asia/Shanghai）`), a label of a person's own included; so
do the scope that an export prints and the caption of a chart. A document's text field names it after the time, and not after a day. A
barcode or a QR code holds the exact UTC text, for a machine to read.

C4 · **Where the form is chosen.** A layout's column: `"format": {"datetime": "second" | "minute" | "date"}`, the only key a column of
instants takes, still schema 1.1. A 2.x template: the optional key `datetime` on a text whose source is a field and on a column of the
table. Without it, to the second.

C5 · **The workbook** writes a date-time cell that holds the local time, and the exact UTC text beside it, by ADR 0024's rule for numbers. An
instant before 1900-03-01, which a workbook's calendar does not have, is text and counted in `inexact_cells`.

C6 · **`aggregation`: `sum` or `none`.** `sum` on an `integer` or `decimal` metric only; a metric that declares nothing is `none`. The platform
adds a `sum` metric and no other:

| Place | A metric that is no sum |
|---|---|
| a layout's 小计 row | empty; on the screen the cell says why |
| a 2.x group sum | `NOT_SUMMED` (422, with the band, the element and the field) |
| a document table's 过次 and 承前 rows | empty |
| its 合计 row | the source's own total: in a 1.x table, and in a 2.x document of the whole snapshot. For one group of several there is none |
| the check that the rows add up to the total | not made; it turned a rate into an integrity failure |
| a board's pie | not offered, refused when saved; one saved before says why it is not drawn. Its slices are shares of the sum |

The source's total of such a metric is shown as the source gave it and is called what it is: 原范围的整体值, not 合计.

C7 · **A rule that came after a document does not hide it.** The two refusals above are asked when a document is saved or published
(`accept` in transport/httpapi/private_documents.go), and not when it is listed or opened (`authorize`). Asked there, one old board would have
refused its owner's whole list.

C8 · **`timezone` on a page of a snapshot** (`RowsPage`), from the frozen query: a client that opens a snapshot without its query can
show its instants. The console says UTC where it does not know a zone, or where the browser does not have it.

C9 · **The console.** A filter on an instant is a date and a time of the dataset's timezone, and the instant is sent. A time that comes twice
is taken as the earlier one, and the line under the field says so; a time that is skipped is refused with the reason. 属于 takes a time a
line, with an offset where one is meant. A mark on such a column is typed the same way. The list of fields says 不相加 of a metric that is
no sum. The template designer offers the three forms and only the metrics that can be a group sum. The conversion from 1.x to 2.0
refuses a 合计 box of a metric that is no sum, since the group sum that would replace it does not exist.

C10 · **Revision 1.5 of the source protocol**: the type and the key, both optional. The checker stops guessing which metrics are sums. R14 (new)
holds the total of every `sum` metric to the rows of the whole read, and F1 those of a narrowed one; a metric that is `none` is not held to
either.

C11 · **A third simulated source**, `transit-contract-demo` with `shipments.transit@1.0.0`: when each shipment was picked up and delivered,
its pieces (a sum) and its hours in transit (not one: the source's figure for the whole read is the longest).

C12 · **Baseline task T13**: find what was delivered from ten in the morning, Shanghai time: 4 clicks, 1 text, 1 page. The held totals are 56 / 13 /
0 / 0 (docs/UX_BASELINE_S07.md).

Also mended: a group sum over rows that all lack a value (S26-B) bound to the empty text, which the 2.x layout took for an integrity failure;
it prints nothing now. And the console did not show the reason of a refusal that names an element from `e65` to `e128`, which a template
may have since S06-B.

## Not in this slice

- The onboarding guide, SECURITY_REVIEW and the notes in ADR 0003, 0004, 0023 and 0024 (S26-D).
- Times finer than a second, a time of day, a duration; a balance that adds up across everything but time (ADR 0028 decision 5).
- The manual's figures: the script that takes them stops at the seventh, on `main` too, since the company picker (S19-B).

## Evidence

- `reporting`: `instant_test.go`: the one text of an instant, the clock in Shanghai, New York, Berlin and Lord Howe (whose clocks move by
  half an hour), the times that come twice, the zones that are refused, which columns may declare `sum`.
- `export/present`, `export/xlsx`, `export/pdf`, `doctemplates`: `instant_test.go` in each: headers, forms, the cells of a workbook by their
  numbers, subtotals, carried sums, the total row, `NOT_SUMMED`.
- `transport/httpapi`: `instant_test.go`: what is refused when saved, and that a document stored before is still listed, opened and withdrawn.
- `adapters/httpsource/conformance`: sources that total a sum wrongly, that compare local times, that declare what is not so.
- `integration`: `instants_and_declared_sums_are_kept_as_they_are`, in memory and on PostgreSQL 16, in process and over HTTP.
- The console: six DOM tests named S26-C against the real server, among them the cases of the Go clock one for one; T13, the console
  script (192 checks), the template centre (41) and the English console (52) in Chrome. The panel, the table, the designer and the board were
  also looked at there.
