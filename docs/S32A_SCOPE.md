# S32-A · Prints without a number, on the server (ADR 0034)

2026-12-24. A picker needs the pick lists of a wave on paper. They have no number, nobody confirms them, and until now the only PDF of them was a preview that says it is not a document. A report can now say that one of its documents may be printed; whoever may open the report plans a run of it, and gets some or all of its documents as one PDF. The console's
part is S32-B.

ADR 0034 was `proposed`: the product owner delegated the open decisions on 2026-12-24 and had not yet answered its two questions. The slice goes by the recommended answers. (On 2026-12-25 the owner answered both, as recommended.)

## What

P1 · **The report says so.** A `document` presentation has `print` (absent: only looked at). Saving a report refuses it on a table (400), and with `NOT_PRINTED` (422) on a template of schema 1.x and on one that shows an issue number.

P2 · **The plan.** `POST /reports/{id}/print-plans` and the same under `/team/reports`, `{snapshot_id, presentation}`: every document of the run in the order of its first row, with what a person knows it by (`fields`, `key`), its rows, pages and size, or why it cannot be printed; and `limits`, what one print may be. Nothing is stored.

P3 · **The print.** `POST …/prints`, `{snapshot_id, presentation, documents: [places in the plan]}` with an `Idempotency-Key`: an export job of format `pdf`. The template version is frozen into it. The worker asks the source again, binds the documents, lays each out by itself and has them drawn as one file. The job's view has
`print: {template_id, template_version, documents}`.

P4 · **The strip.** `PRINTED <local time with offset> - <job id>` on every page, where a preview has its warning and an issued document its stamp.

P5 · **The audit.** `report.print` with the job's id (migration 023 lets the audit's table take the action). `GET /capabilities` has `printing`.

## Decisions of this slice

- **A run of a version that is no longer the published one prints nothing**: 409 `SUPERSEDED`, for the plan and the print, in both spaces. Paper made from it would be what nobody stands behind any longer. A job that was admitted before the change is still made: it is what the reader asked for when it was allowed, as with an export.
- **The plan measures, the print repeats.** The plan lays out every document as the print will, without a render. The print does it again and fails as a whole if one does not fit: a stack with a gap nobody mentions is worse than none.
- **Bounds are the renderer's.** 500 documents, 1000 pages, 12 MiB of laid-out pages: the largest print of every sample of the pack is then a file an artifact can hold (docs/CAPACITY.md "Prints"). The client divides, because only it knows which documents the person picked.
- **All rows in memory, and so at most 20,000 of them and 16 MiB.** A document's rows may lie anywhere in the result; asking the report to be sorted by the group would be one more rule for its author.
- **Two plans at a time** in one server: each lays out up to 2,000 documents.
- **The time on the paper is the report's timezone**, with its offset. The people who read it are on the floor; the file's own date stays in UTC.
- **A print is an export** for the quotas, the lifetime, the download and the sweep. The register of issued documents knows nothing of it.

## Not in this slice

- The console: 打印 on a report's page, the choice of documents and the editor's switch are S32-B.
- Prints by a schedule, prints sent to a printer, and an archive of one file for each document (ADR 0034 "Alternatives").

## Checked

- The service: a small run and one of 2,500 rows, the stamp, the key, what is refused before a job, the source's withdrawal between the admission and the render and before a download, files that are no print (`reporting/print_test.go`).
- Which templates and which documents (`doctemplates/print_test.go`); that the issuer binds what the job froze and asks for the owner's pictures again (`issuance/print_test.go`).
- Typst itself (`export/pdf/typst_print_test.go`): each document has the pages, page numbers and values it has alone; the widest stamp fits every preset; codes and pictures; both bounds from below and above; the same print is the same bytes; the largest print of the heaviest samples with half of a render's memory.
- The routes in both spaces, what each role and each other person gets, a report changed or withdrawn between, the audit's event (`transport/httpapi/prints_test.go`); `docs/openapi.json` against the routes.
- Both stores: a print outlives its file as a job that says what was printed (`integration/prints_test.go`); migration 023 up, refused down, accepted down and up again, against `integration/testdata/catalog_023.txt`.
