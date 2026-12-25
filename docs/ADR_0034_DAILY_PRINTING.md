# ADR 0034 · Daily printing: documents and labels without a number, many at a time

Date: 2026-12-24. Status: **accepted** by the product owner on 2026-12-25. It is milestone M4 of docs/ROADMAP.md, with the batches of issues ADR 0025 decided (S24-B, S24-C). On 2026-12-24 the product owner delegated the open decisions ("你作为企业报表专家，你来帮我确定，并完成所有的实现").
By CODING_STANDARDS.md that starts the work and is not the answer to who may print what, which is the owner's: those are the questions at the end, and the work went by the recommended answers. The owner has since answered both.

## Context

A warehouse prints the pick lists of a wave, the labels of a set of cartons, the hand-over lists of a truck. Nobody numbers them and no system confirms them. The platform has the templates and the layout, and two ways to a PDF, neither of which is this one:

- a **preview** is one document, by its row, with `PREVIEW - NOT AN ISSUED DOCUMENT` across the strip that every template keeps free, so that nobody uses it;
- an **issue** (ADR 0003) is one document with a number of the source product, which authorizes it, confirms the file and answers for it. A pick list has no number to ask for, and a product read directly (ADR 0032) can confirm none.

ADR 0031 left it here: a document presentation of a report is shown "marked as a preview as today; a print without that mark is M4's decision".

What was measured (this machine, the pinned Typst with its 15 s and 2 GiB, the samples of the pack): 500 pick lists of one page render in 3.2 s, 1000 carton labels in 2.6 s, 300 orders of two pages in 3.7 s, all as one PDF. What ends it is weight and not time: 300 pro-forma invoices run out of the 2 GiB, and 500 pick lists are
more than the 8 MiB an artifact may have. Both follow the size of the laid-out pages: the file is at most about half of it. With the bound of decision 5 all 37 samples of the pack were filled up to it: each is drawn within 3.8 s, and the largest file is 6.2 MiB (docs/CAPACITY.md "Prints").

## Decision

1. **A print is a file made from a run of a report, through one of the report's document templates, without a number.** It is an export in everything but its look: a job of the reader's, from the reader's frozen snapshot, under the reader's rights, quotas and result lifetime, asked again at every download. It is not an issue: no number is asked
   for, no product confirms it, the register of issued documents does not know it.
2. **The report says what may be printed.** A `document` presentation of a report may carry `print: true`. Whoever may open the report may then print that document from a run of it, and nothing else may be printed: there is no route that prints a template by itself. In the shared space the report takes effect when a second person publishes it (ADR 0018),
   so two people have agreed that this document goes out without a number. What is printed is the template version the report pins: publishing the report approves it (ADR 0031 decision 4), whether or not the template is published by itself. **The version of the report that was run must be the one that is published now**, in one's own space too:
   a draft is looked at and not printed, and once a report is replaced or withdrawn its earlier runs print nothing more (409 `SUPERSEDED`).
3. **A template that shows an issue number cannot be printed.** It is meant to be issued; a print of it would have a place for a number and none in it. Nor can a template of schema 1.x, which puts one row beside a table of the whole result and so makes no set of documents. Saving a report that says otherwise is refused, and so is the print.
4. **A print says what it is, in the strip.** Where a preview has its warning and an issued document its stamp, a print has `PRINTED 2026-12-24 14:03:11 +08:00 - <id>`: when, by the clock of the report's timezone and with its offset, and from which job, so that two copies on the floor can be told apart and one can be traced to the person who made it. No template can remove it, and none has to make room for it: the strip is
   free on every page of every template.
5. **All documents of a run, or the ones that were picked, in one file.** A template that has a group makes one document of each group (an order, a carton), in the order of the result; one without makes one of the whole result, or, when it has no table (a label), one of each row. `POST …/print-plans` lists every document with its rows, its pages and its size, and says what one print may be; `POST …/prints` makes one file of those that are named.
   A print is at most 500 documents, 1000 pages and 12 MiB of laid-out pages, which keeps it within a renderer's time and memory and within an artifact. More is several prints: the client divides the selection by the plan's numbers. A plan lists at most 2,000 documents.
6. **All or nothing, and said beforehand.** The plan lays out every document. One that does not fit is named with its place and reason, and is left out of what can be printed until somebody decides: half a wave printed without a word is worse than none. The job lays them out again and fails as a whole.
7. **From a large result too** (ADR 0033). A wave of 300 orders has more than 1000 lines. The rows of the run are read together, so a report need not be sorted by the fields its template groups by: at most 20,000 rows and 16 MiB of them (409 `RESULT_TOO_LARGE` beyond). One document has at most 1000 rows.
8. **It is audited**: `report.print`, with the id of the print job, which is the id that stands on the paper. The job says which report, version and template it was, and how many documents.
9. **A batch of issues stays what ADR 0025 decided** (decisions 7 to 10): many ordinary issues, planned by the server and paced by the page. A page never offers both for one document: a template with a number is issued, one without is printed.

## Alternatives

- **A flag on the template.** The template would then be printable everywhere it is reachable, and the schema of every template would change. The report is what a reader opens, and publishing it is already the act that a second person approves.
- **A right of its own ("printer").** Who may read the data can already take it as a workbook or a PDF of the table. A right that stops only the form would stop nothing.
- **No mark at all.** The floor asks when a list was printed as soon as there are two of them, and a formal-looking paper without a number and without a word is what ADR 0003 exists to prevent.
- **One PDF for each document, in an archive.** Hundreds of files to open and print one by one.
- **Joining PDFs of any size.** Possible, with a library that keeps PDF/A, or one of our own; a printer's job of a thousand pages is large enough to be worth cutting.
- **Sending it to a printer.** The browser prints. A print server is another system with its own rights.

## Slices

| Slice | What |
|---|---|
| S24-B | Batches of issues on the server (ADR 0025) |
| S32-A | Prints on the server: `print` in the report, the plan, the job, the strip, the audit (docs/S32A_SCOPE.md) |
| S32-B | The console: 打印 on a report's page, the choice of documents, the editor's switch; the acceptance task |
| S24-C | The console's issue page: 作废 and 批量出具 (ADR 0025) |

M4 is accepted when this passes in the real browser in CI: a person on the floor opens the report of a wave of several hundred orders, picks some or takes all, and gets one PDF with every document in order; and an issuer issues a batch, each with its own number.

## Consequences

- A report gains a field that an older server does not know and refuses. Migrations: the label of a batch (S24-B), and the audit's action.
- A deployment without the PDF renderer prints nothing, and says so, as for previews.
- Sizes follow the samples on one machine. A slower one may need smaller prints: the bounds are constants, and a print that runs out of its time fails with `BUDGET_EXCEEDED`.

Note, 2026-12-25. ADR 0035 (labels are designed here and printed by PHI; accepted by the owner on 2026-12-24, on the branch `docs/adr-0035-labels-and-phi`) was written beside this one and leaves to it what "a document that is neither a preview nor an issue" is: decisions 1 to 8 above. How the two fit:

- **What is built is one PDF that a person prints with the browser.** ADR 0035 leaves that way as it is. It asks for more where a document goes to PHI: one job for each document and never the merged file, so that a print that breaks off can be continued. That hand-over is not built; it needs PHI's side first and is a slice after M4.
- **A label printed here is one of the four label presets of schema 2.x**, as a page of a PDF. ADR 0035 has another kind of template for what the floor prints by the hundred every morning. Until it exists, and in a deployment without PHI, the presets are what there is.

## Questions for the product owner

1. **May whoever can open a report print the documents its author allowed, without a number and without another right?** Recommended: yes; a second person publishes the report.
2. **Is `PRINTED <time> - <id>` in the strip what such a paper should say?** Recommended: yes, on every page, and no way to turn it off.

## The owner's answers (2026-12-25)

The owner was shown each question with its recommended answer and agreed to all of them, as recommended.

1. Whoever can open a report may print the documents its author allowed, without a number and without another right.
2. `PRINTED <time> - <id>` stands in the strip of every page, and nothing turns it off.
