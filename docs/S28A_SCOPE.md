# S28-A · The report: the document, its store and its routes

2026-12-24. The first slice of milestone M1 (docs/ADR_0031_THE_REPORT.md, docs/ROADMAP.md). After it a report can be saved, listed, opened, published by a
second person, withdrawn and deleted over the API. It cannot be run yet (S28-B), and the console does not show it (S28-C, S28-D).

**On whose word.** ADR 0031 has two questions for the product owner. On 2026-12-24 the owner delegated them ("you decide, as the expert on enterprise
reports, and complete the implementation"). This slice builds on the recommended answer to each. By CODING_STANDARDS.md that starts the work and is not
the owner's answer, so the ADR stayed `proposed` until the owner gave both on 2026-12-25, as recommended. What the answers would change is small and in one place each: who sees a published report is
`reportRoutes.list` and `reportRoutes.view`; what a `viewer` may do in the workbench is not touched here.

## What

| Part | Content |
|---|---|
| `reports` | The document (`Document`), its shape (`Validate`), its fit to a dataset (`Check`), its parameters made into a query (`Resolve`, used by S28-B; `Defaults`), the store's interface and the rules both stores share. Standard library, `reporting` and `layouts` only. |
| `storage/memory`, `storage/postgres` | The two stores. Migration 017 adds `reports`, `report_versions`, `report_releases` and the audit's kind `report`. |
| `transport/httpapi` | `WithReports`: `/reports` and `/team/reports` (docs/API.md "Reports"). |
| `server`, `cmd/reporting-demo` | The routes are mounted in every deployment: they need nothing but the store, so there is no setting. |

## Decisions of this slice

1. **Everything a query needs is decided once.** The companies, the as-of date and every filter the dataset requires is a parameter or a fixed value, never
   both and never neither. The two that every query needs are always `required`. A save refuses anything else, so a published report can be refused later
   only for the reader's own values and rights.
2. **What a relative date means.** It is said on the calendar of the dataset's timezone at the moment of the run. `last_7_days` is today and the six days
   before. `this_month` and `this_year` are whole, to their last day. On a `datetime` column a day begins at its first instant and ends at its last second,
   also on the days a clock is put forward or back; `eq`, `ne` and `in` on an instant take no relative date, because no instant equals a day.
3. **The version of the dataset may change between versions of a report; the product and the dataset may not.** A dataset's new version is the usual reason
   for a new version of a report. Another dataset is another report.
4. **Who works on a shared report sees its drafts; a reader does not.** For the templates every `viewer` can open an unpublished version. For reports the
   drafts are the designers' and the publishers' (`403 AUTH_ROLE_DENIED` for others): a reader who opened a half-made report would take its numbers for the
   report's.
5. **A report whose dataset version has left the catalogue** is gone for readers. Those who work on it see it marked, and may open it while any version of the
   dataset is left, so as to move it. Withdrawing and deleting ask no product, so an outage cannot keep a wrong report published.
6. **A listing asks every product at the same time and waits five seconds for each.** One that does not answer is named in `unavailable`. One that refuses the
   person is left out without a word, as is one the person is not bound to.
7. **The approval covers the pinned templates**: whoever saved a template version that a report pins cannot publish the report.
8. **Deleting leaves a tombstone.** The application role never deletes a row. The report is no longer listed, found or counted; its versions stay.
9. **Versions and releases are never rewritten.** The application role has no `UPDATE` on the two tables, and the server refuses to start as a role that has.

## Not in this slice

A run and an export through the report (S28-B), the console (S28-C, S28-D), a schedule of a report and the embed (S28-E). A purge of deleted reports: they
are small, and the operator can remove them (docs/OPERATIONS.md "Reports").

## Also fixed

The console's audit page did not know `issue.cancel`, which S24-A records, and answered "无法验证" for the whole page when a document had been cancelled. It
knows it now, and `report`.

## Checked

`reports`: 40 refusals of a shape, 12 of a fit, the resolution against dates computed by hand, and the boundary of a day at every quarter of an hour in zones
that skip and repeat midnight. The store's contract on memory, on PostgreSQL 16 and as the application role under row-level security, with concurrent saves
and releases. Migration 017 up, down and refused with reports in it. The routes: who sees what as designer, publisher and reader, a product that is silent,
that refuses and whose dataset has moved on, the approval, the audit, the headers of every route, and the OpenAPI description against the bound routes.
