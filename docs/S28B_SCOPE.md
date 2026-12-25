# S28-B · Running a report

2026-12-24. The second slice of milestone M1 (docs/ADR_0031_THE_REPORT.md decision 3, docs/ROADMAP.md). A reader can run a published report over the API: give its
parameters, read the frozen rows, take the workbook or the PDF. The console's page is S28-C. The ADR's two questions were still the product owner's (answered on 2026-12-25, as recommended); this
slice, like S28-A, builds on the recommended answers.

## What

| Part | Content |
|---|---|
| `POST /reports/{id}/runs`, `/team/reports/{id}/runs` | The parameters resolved into a query, admitted as the caller's own snapshot job. A `viewer`'s. |
| `POST /reports/{id}/exports`, `/team/reports/{id}/exports` | A file of a run through the report's table. A `viewer`'s; audited as `export.submit`. |
| `reporting.ReportRun` | Which report a job is a run of: id, version, space, name and the resolved parameters. On the job, on its snapshot, on the job of its export and in the job view (`report`). |
| Both export writers | The workbook's `Metadata` ends with the report and its parameters; the PDF's meta line names the report's version where it would name a layout's. |
| Both stores | Retention clears the parameters with the query and keeps which report it was. No migration: the jobs' payload carries it. |

## Decisions of this slice

1. **A run is a snapshot like any other.** The core gets a query and the word of which report it came from. The source authorizes that query for this person, and
   the quotas, the row limits and the lifetimes are the ones a snapshot already has. There is no second way to read data.
2. **A reader names the version they were shown.** When another was published in between, the answer is 409 with `SUPERSEDED`: the parameters may have changed,
   and a run of a report the reader has not seen would be taken for the one they have. Those who work on the report may run any version.
3. **The export is by a route of the report, not an option of `/exports`.** `/exports` keeps its meaning (the whole snapshot, or a layout). The report's route takes
   the run and nothing else, so the file is always the version that was run, also after another was published or this one withdrawn. After the report is
   deleted the route is 404; the whole snapshot can still be exported.
4. **The key binds the report.** A run's request hash covers the query, the report's version and the parameters; an export's covers the report's version. A
   snapshot or an export without a report has the hash it always had, so no stored job changes.
5. **What was asked is data.** The parameters are values of the query, a customer's number perhaps. Retention removes them when it removes the query, and
   reading a job that kept them is an integrity failure.
6. **The limits are not raised.** A result over the snapshot's row limit fails as it does today (S29 changes that). The page of S28-C says so and names the
   parameters that narrow it.

## Found on the way

The durable store reduces jobs in SQL and not through `ReduceJob`. The test on PostgreSQL found that the parameters stayed there; the statement removes them
now. The sweep (`reporting-migrate sweep`) must be the same version as the server: an older one leaves the parameters, and the job then cannot be read (docs/OPERATIONS.md "Reports").

## Not in this slice

The console (S28-C, S28-D), a schedule and the embed (S28-E). A run through a document template needs no route of its own: the template's `previews` route
takes the run's snapshot.

## Checked

`reporting`: the provenance on the job, the snapshot and the export; the hashes; the refusals; the reduced shape. Retention on memory and on PostgreSQL 16.
`transport/httpapi`: a viewer runs a published report and reads back the workbook cell by cell; the refusals by name and never by value; a newer version; a key
used twice; a foreign run; a format the report does not offer. The PDF's meta line. The OpenAPI description against the bound routes.
