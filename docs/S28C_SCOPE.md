# S28-C · The page a person opens a report on

2026-12-24. The third slice of milestone M1 (docs/ADR_0031_THE_REPORT.md decision 5, docs/ROADMAP.md). A person who may only read signs in, opens a published report
by its name, changes a condition, runs it, reads the table and takes the workbook, and never meets a design tool. CI walks that task in a real browser. The
ADR's two questions were still the product owner's (answered on 2026-12-25, as recommended); this slice, like S28-A and S28-B, builds on the recommended answers.

## What

| Part | Content |
|---|---|
| `console/assets/reports.js` | The list (the team's reports, then one's own, by folder, with a search) and the page of one report: its conditions, 运行 and 取消, the table with its totals, the files, the previews of its documents, one's own latest runs. |
| `#reports` | The first page after sign-in, the rail's first entry and where the brand leads. `#reports/team/<id>` and `#reports/my/<id>` are the address of a report and survive a browser sign-in. The workbench is 工作台 in the rail. |
| The task list | A run of a report stands under the report's name and conditions, with 打开报表, which shows that run without running again, and 原始数据. |
| `filters.js`, `companies.js` | The value control of one field and operator, and the company picker, usable outside the query panel: a condition of a report is asked with the control the workbench uses. |
| The demo | `REPORTING_DEMO_READER_TOKEN`: a third person, who holds `viewer` alone. `scripts/demo_reports.mjs`: two published reports, for the seed script and the browser scripts. |

## Decisions of this slice

1. **The page asks the report's routes and nothing beside them.** It holds no query. What was run, with what, and which rows is what the server says of the job.
2. **All rows of a run are read before the table is shown**, at most the 1000 a snapshot has today, a hundred at a time. The subtotals on the screen are then the
   ones in the file. S29, which raises the limit, has to page here.
3. **A result over the limit names the way out**: the conditions of this report that narrow the rows. A report without one says to ask who published it.
4. **What the author fixed is written on the page** (报表已定的条件), because a reader must know what the figures leave out.
5. **A relative date shows what it is now** when it is the report's default (the server resolved it on opening); another one says on whose calendar it will be
   worked out. The person sees the date that was used in the result.
6. **A page that was replaced says so and does not run.** After `SUPERSEDED` the new version is opened, with its own conditions, and the person runs it.
7. **An answer that never came is asked again under the same key**, so the same conditions do not run twice.
8. **A number may be typed with fewer decimal places than its column has.** 40 is sent as 40.0 where the scale is one, by the digits and never through a float.
   Before, the workbench refused it and told the person to write the zeros. More places than the column has are still refused.

## What it costs

Those who start at the workbench pay one click and one page switch more: T1 and the team's T8 (docs/UX_BASELINE_S07.md). The held numbers go from 56 / 13 to
57 / 14 and from 25 / 8 to 26 / 9. The reader's task is held at 5 clicks and no page switch.

## Found on the way

White on the primary button was 4.17 : 1 in the dark scheme while the pointer was on it, on every page. It is 4.63 : 1 now.

## Not in this slice

Saving the workbench's query as a report, the editor and publication in the console (S28-D); a schedule of a report, `report=` in the embed and the manual's
chapter (S28-E). The rail still shows a viewer the design pages, as before: what a viewer sees there is not decided by ADR 0031.

## Checked

DOM: the reader's task from the list to the workbook's cells, read back; the list's order, search, silent products, empty and failed states and a malformed
answer; every refusal by its condition; the same key after a lost answer; cancelling; a newer version; a withdrawn report; subtotals over two pages of rows and a
page that does not fit the others; every kind of control, an instant in the dataset's timezone, a document's preview; what stays after signing out. Real Chrome: the
reader's task; the list and two reports at 1440, 768 and 390, light and dark (overflow, contrast); the same in English. The demo's third person in Go.
