# S30-A · The platform adds up the rows it holds (ADR 0036)

2026-12-25. The first slice of milestone M5 (docs/ADR_0036_SUMMARIES.md). Whoever may read a frozen result may ask for its rows in groups, with exact sums and the number of rows of each.

## What

| Part | Content |
|---|---|
| `reporting/summary.go` | What may be asked (`Summary`: one to three levels of groups, one across, up to eight metrics, an order, the first few), the periods of a date, the sums, the bounds. |
| `reporting/summary_service.go` | The same checks as a page of rows; a large result read by four readers at a time, two requests at a time in one server, and the source asked once more after. |
| `POST /snapshots/{id}/summaries` | Up to twelve summaries of one snapshot in one pass (docs/API.md "Summaries"). |
| `cmd/capacity -large` | Also measures one summary and four (docs/CAPACITY.md "Large results"). |

## Decisions of this slice

1. **A request is made whole or not at all.** A refusal names the entry (`1.rows.0`), the reason and the bound that was passed, and no value of the data.
2. **The total line has the source's own text for the total**, after the platform's sum was found equal to it.
3. **What the order does not tell apart is ordered by its key**, and what has no value comes last in both directions: the same result always gives the same lines.
4. **A summary takes a place among the caller's `queries_in_flight`**, as a page of rows does. It is no job and leaves nothing behind.

## Not in this slice

Averages, ratios, the smallest and the largest, a count of distinct values: none of them follows from a source's word that a metric may be added.

## Checked

Every sum against one worked out in the test by other means; the ISO weeks around the ends of years and the days of a timezone; a source whose total is not the sum of its rows (refused as an integrity failure); every bound at it and one past it; a large result whose part is lost or changed; an access withdrawn while the rows are read.
