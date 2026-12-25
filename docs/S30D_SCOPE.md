# S30-D · Charts of the whole result on a dashboard, and the acceptance of M5 (ADR 0036 decision 9)

2026-12-25. The last slice of milestone M5. A chart on a dashboard may draw the groups of the whole frozen result and not only the rows of a page.

## What

| Part | Content |
|---|---|
| `groups` on a bar, a line or a pie | `{by}`, the period of a date, or `{top}`, the first few, or neither: all groups. `dashboards.Validate` holds its shape, and saving and publishing hold it to the dataset. |
| The card of a chart | A choice of what it draws: 当前页的行, or 整个结果 by day … year, all groups, the first 5, 10 or 20. The figures are under the chart. |
| Task S1 | The acceptance of M5 in the real browser, in CI (docs/UX_BASELINE_S07.md). |

## Decisions of this slice

1. **A chart that does not say so is what it was.** No dashboard changes by itself, and a document without `groups` is written as before.
2. **Groups of time stand in the order of time; others from the largest down.** So "the first five" means the five largest, and only where there is no period.
3. **All charts of a board are one request**, and an answer is kept while its snapshot is on show: moving a card or turning a page asks for nothing.
4. **A preview has no groups.** It is the first rows only; the card says that a snapshot is needed.
5. **Large results too.** The page said that a dashboard needs a result of at most 1000 rows. That was never so on the page, and is no longer said.

## Not in this slice

A dashboard over several datasets. A dashboard for those who may only read: it stays the designer's (ADR 0031).

## Checked

The shape and the dataset's word in Go; the cards, what is asked and when, a failure and the way back, the saved document in jsdom against the real server. S1 works out all of its 23,456 rows by itself and holds the levels, the cross-tab by week and the sheet of the workbook to them.
