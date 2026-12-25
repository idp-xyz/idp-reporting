# ADR 0031 · The report: a published object a person opens by name, gives its parameters, and runs

Date: 2026-12-23. Status: **accepted** by the product owner on 2026-12-25. Decision 4 says who may see what, which is the product owner's (CODING_STANDARDS.md);
the owner's answers to the two questions are at the end. The rest is engineering's. It is milestone M1 of
docs/ROADMAP.md (ADR 0030) and S28 of ADR 0027. It reopens the "report object" ADR 0024 rejected; ADR 0024's reason stands for an
export, which names a snapshot and a layout.

Note, 2026-12-24: on that day the product owner delegated the open decisions ("you decide, as the expert on enterprise reports, and complete the
implementation"). The work has begun on the recommended answer to both questions. By CODING_STANDARDS.md a delegation starts the work and is not the answer,
so the status stayed `proposed` until the owner answered them on 2026-12-25. S28-A (docs/S28A_SCOPE.md) made decisions 1, 2, 4 and 7 precise: what each relative
date means, that a report may move to another version of its dataset and not to another dataset, that drafts of the shared space are not a reader's, and that a
deleted report stays as a row. S28-C (docs/S28C_SCOPE.md) built the page and made the reports the first page. S28-D (docs/S28D_SCOPE.md) built the editor and
publication in the console; the table is made on the workbench. S28-E (docs/S28E_SCOPE.md) made decision 5 precise: the four codes a refused run ends with, and
that a schedule of a report of one's own takes its latest version. S28-B (docs/S28B_SCOPE.md) made decision 3 precise: a reader runs the version they were shown, and an export of a run has a
route of the report and not an option of `/exports`.

## Context

A person who reads reports has nothing to open. To see the receivables of last month they choose a dataset in the workbench, type
the companies and the date, add filters, freeze a snapshot, find a layout and export, which is a designer's work done again by every
reader every time. What exists is close to what is needed, and nothing ties it together:

- a query (`QuerySpec`) has every value a report would need, all typed by the person, none named, defaulted or fixed by an author;
- a layout is a table's columns, formats, subtotals and marks for one dataset, and holds no query (ADR 0024);
- a document template is the page form of a result (ADR 0004), bound to a dataset, and holds no query either;
- a schedule holds a query under a name, and nobody but its owner can see it (ADR 0020);
- versions, publication and a second person's approval exist in one's own space and in the tenant's shared space (ADR 0011,
  ADR 0018), but the shared space holds **document templates only**: layouts and dashboards are still private to the person who made
  them (S21-B, parked).

## Decision

1. **A report is a versioned document that says what to ask and how to show it.** It holds no row, no value of the data and no
   right. A version has:
   - a name, a description and a folder (a text; the list groups by it);
   - the dataset version it reads (`integration_id`, `dataset`), pinned as in every other design;
   - its **parameters** and its **fixed** values (decision 2), and its sort;
   - its **presentations**, 1 to 8: at most one `table`, which carries the columns, labels, formats, subtotals, marks, title and
     footnote of ADR 0024 **inside the report**; and `document` entries, each a template of the same space pinned by id and version;
   - the export formats it offers.
2. **A parameter names one value of the query; the author fixes the rest.** A parameter has an id, a label, a help text, whether it
   is required, and a target: the company scope, the as-of date, or one filter the dataset declares (a field and an operator,
   ADR 0023). Everything that is not a parameter is fixed by the author or absent. A default is a literal or a relative date
   (`today`, `yesterday`, `month_start`, `last_month_end`; for a period `this_month`, `last_month`, `last_7_days`, `last_30_days`,
   `this_year`), resolved in the dataset's time zone when the report runs. Saving checks the report against the dataset: a
   declared-required filter that is neither a parameter nor fixed is refused. Running resolves the parameters into a `QuerySpec`
   and hands it to the validation every query passes. A report can ask nothing a query cannot.
3. **A run is the reader's own frozen snapshot.** `POST …/reports/{id}/runs` with the parameters admits a snapshot job of the
   reader's, under the reader's binding and quotas; the source decides the read for the reader (ADR 0030 keeps this). The job
   records the report's id and version and the resolved parameters. The table is shown from the snapshot, and an export is made from
   the same snapshot through the report's table, so the screen, the workbook and the PDF hold the same rows. A document presentation
   shows the reader's snapshot through the pinned template, marked as a preview as today; a print without that mark is M4's
   decision. Until S29 a result over 1000 rows is refused, and the page says so and names the parameter that would narrow it.
4. **A person sees a report exactly when they could run it** (Q1). A report lives in one's own space (我的) or the tenant's shared
   space (团队), as templates do. One's own is one's own. A published report of the shared space is seen by every `viewer` of the
   tenant who is bound to its product **and** whose catalogue, as the source answers it now, holds its dataset version. There is no
   list of readers on a report: rights stay with the data. The listing asks each product for its catalogue once; when a product does
   not answer, its reports are left out and the page names the product.
   - **A report is never a right, and never a restriction.** A fixed filter is a convenience of the author's. A reader who may query
     the dataset can ask for the rest in the workbench (Q2). The report editor says so beside the fixed values.
   - A `designer` saves versions, a `publisher` publishes them, and in the shared space not the person who saved them (ADR 0018
     decision 3). The approval covers what the version pins: a publisher who saved a pinned template version cannot approve it either.
5. **A schedule can name a report.** Beside a query, a schedule may hold a report and its parameters. Each occurrence runs the version
   published at that time, with relative dates resolved for the occurrence. A report that is withdrawn, or whose new version needs a
   parameter the schedule lacks, ends the run `refused` with a code that says which; the schedule stays. Any `viewer` schedules a
   report for themselves, which is most of what S16-D's subscription was for. S16-D's shared calendar stays parked.
6. **The list of reports is the first page for everyone.** 报表 becomes the first entry and the page after sign-in (this amends ADR 0011,
   which made the workbench the home). The workbench stays the designer's tool and gains 存为报表: the query and the columns on the
   screen become a report's draft, and the person picks which values are parameters. The embed route `/embed/report` accepts
   `report=<id>` beside `dataset=`, so that a product can put one report in its own page.
7. **The store: tables of its own.** Reports, their versions and their releases are rows, not one document per owner. The design store
   keeps at most 16 to 64 records of 20 versions in one 8 MiB document per owner, which is right for one person's layouts and wrong for
   a tenant's reports. Bounds: 1000 reports in a space, 50 versions each, 128 KiB a version. Row-level security as for the designs.
   Saving, publishing and withdrawing are audited as for the other designs; publication fails closed.

What does not change: the adapter contract, the source protocol, `QuerySpec` and its hash, layouts, templates, dashboards, and every
route of today. Nothing a source must implement follows from this ADR.

## Alternatives

- **A report that points at a saved layout.** It would need layouts in the shared space first (S21-B), two saves and two approvals for
  one report, and a rule for a layout that changes under a published report. The table inside the report has none of these. A saved
  layout can be copied into a report, and layouts stay what they are for the workbench.
- **Name a query and stop there.** It opens, but it cannot say how the result looks or offer a page form, so the reader still designs.
- **Readers named on each report.** A second system of rights beside the source's, able to disagree with it: a name on the list with no
  right to the data opens an empty or refused report, and a report hidden from someone who may read its data protects nothing. If a
  tenant wants to tidy who is offered what, folders and favourites do it without claiming to be security.
- **Reports in the design store.** One row per owner holds everything: every save would rewrite all of a tenant's reports.

## Slices

| Slice | What |
|---|---|
| S28-A | The report in the core and both stores, validated against the dataset; the routes of one's own and the shared space; release and approval; audit |
| S28-B | Runs: parameters resolved, the job's provenance, the export through the report's table |
| S28-C | The console's 报表 page and the page of one report (parameters, run, table, documents, export); the first page after sign-in |
| S28-D | 存为报表 and the editor; publication in the console |
| S28-E | A schedule of a report; `report=` in the embed; the manual's chapter and the English catalogue |

M1 is accepted when a baseline task passes in the real browser in CI: a person who is only a `viewer` signs in, opens a published
report by name, changes a parameter, runs it and downloads the workbook, without entering a designer.

## Consequences

- The job of a run keeps the parameters a person chose (a customer's id, a period). Queries and schedules store the same today, so the
  platform keeps no new kind of business data.
- A dataset version that leaves the catalogue takes its reports out of every reader's list. Designers see them marked, and a new report
  version on the new dataset version is the way back.
- The dashboards are not in this slice. A dashboard of reports comes with M5, where a chart has something to draw.

## Questions for the product owner

1. **Who sees a published shared report?** Recommended: everyone in the tenant who may read its data now (decision 4), with no list of
   readers on the report. The other answer is a list of people or groups per report; the platform has no groups today, and they would
   have to come from the bindings file first.
2. **May a person who is only a `viewer` go on querying datasets freely in the workbench?** Recommended: yes, as today, because the
   data's own rights are the limit. The other answer is a narrower role that opens published reports and nothing else; it can be added
   later without changing anything above, and it would make fixed filters a real limit for those people.

## The owner's answers (2026-12-25)

The owner was shown each question with its recommended answer and agreed to all of them, as recommended.

1. Everyone in the tenant who may read a published report's data sees it. There is no list of readers on the report.
2. A person who is only a `viewer` goes on querying datasets freely: the data's own rights are the limit.
