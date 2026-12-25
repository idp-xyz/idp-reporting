# S28-E · A report that runs by itself, and one in a product's own page

2026-12-24. The fifth and last slice of milestone M1 (docs/ADR_0031_THE_REPORT.md decisions 5 and 6, docs/ROADMAP.md). A reader opens a report, fills in its conditions
and presses 设为定时; every occurrence runs what is published then, for that day. A product puts one report in its own page. The manual gets the chapter on reports, and
its figures are taken again. The ADR's two questions were still the product owner's (answered on 2026-12-25, as recommended); this slice builds on the recommended answers.

## What

| Part | Content |
|---|---|
| `reporting.ScheduledReport` | A schedule holds a query, or a report's id, its space and the parameters its owner gave. |
| `reporting.ReportSource`, `reports.Scheduled` | How the scheduler asks for a report: the version on offer, its query for a moment, its table for the file. The core knows no more of reports than this. |
| `reports.Plan`, `reports.FileOf` | One implementation of "run a report" for a run by hand and one by the clock. |
| 设为定时 on a report | The conditions as they are on the page. A condition set to a fixed date is named before the schedule is made. |
| 定时报表 | The list names the report and links to it; a run says the version it took, opens in its report, and says what to do when it was refused. |
| `/embed/report?report=<id>` | One published report of the shared space in a product's page. |
| The manual | The chapter 报表; all figures from the console of today. |

## Decisions of this slice

1. **A schedule keeps what was asked, not what it came to.** "Yesterday" stays "yesterday" and is resolved for each occurrence's day, on the calendar of the dataset's
   timezone. A condition the person left at the report's default is kept as it stood on the page, so a later change of the default does not change what they asked.
2. **What is published at the occurrence is what runs.** Of a report of one's own it is the latest version, as a run by hand takes.
3. **Four codes for a report that cannot be run as asked** (`REPORT_WITHDRAWN`, `REPORT_PARAMETERS_CHANGED`, `REPORT_FORMAT_REMOVED`, `REPORT_DOES_NOT_FIT`). The run ends
   `refused`, no job is submitted, the schedule stays: published again, it runs again. The reader's own rights keep their codes.
4. **Checked when it is made and when it is resumed**, with the answers a run by hand would get, naming the condition.
5. **A run that another server takes over asks for the version it finds.** The job's key has the version in it, so a publication between two servers cannot turn into a
   conflict that ends the run. Without a publication in between, the key is the same and the job is not made twice.
6. **The names are kept with the schedule.** The list can say which report and which conditions, also when the report is gone.
7. **The embed shows one report and nothing around it.** No list, no schedule, no way to another report. What is not published, not there, or of another product is one
   refusal. It takes no focus from the product's page and reads no row before 运行.

## Not in this slice

A schedule others can subscribe to (S16-D, parked). A report of one's own in the embed. A mail with the file.

## Checked

Go: the run at an occurrence takes the version and the day of that occurrence; each change of the report with its code, the schedule staying; one's own report; the
takeover between two servers; the routes, each refusal compared whole; the round trip in both stores. DOM, against the real server: the button, the dialog, the list, the runs
and what each refusal says; the embed's view, its refusals and its focus. Real Chrome: docs/HISTORY.md says which runs.
