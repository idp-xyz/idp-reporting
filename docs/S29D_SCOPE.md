# S29-D · Large results in the console, the acceptance of M3 and its measurements

2026-12-24. The last slice of milestone M3 (docs/ADR_0033_LARGE_RESULTS.md). A reader opens a detail report of tens of thousands of rows, goes to any page and takes the whole workbook.

## What

| Part | Content |
|---|---|
| A report's page, the workbench | A large result has 100 rows to a page: first, back, next, last, and the number of a page to go to. The page says how many rows there are, that the totals are of all of them, and that it downloads as Excel and not as PDF. |
| The editor of reports | Says when subtotals would need another order of the rows. |
| The datasets page | "At most this many rows in one read", the definition's `max_rows`. |
| The capabilities page | The rows a person may hold. |
| The demo | `-lines N`: the product `lines-contract-demo`, with N rows. |
| Task L1 | The acceptance of M3 in the real browser, in CI (docs/UX_BASELINE_S07.md). |
| `cmd/capacity -large` | The measurements in docs/CAPACITY.md "Large results". |

## Decisions of this slice

1. **Subtotals are in the workbook and not on the page.** A page of 100 rows can begin in the middle of a group; a subtotal of the part that shows would be a wrong number under a right name.
2. **A refusal leaves the result where it is.** `RESULT_TOO_LARGE` and `SUBTOTAL_NEEDS_ORDER` say what cannot be done with a result that is still good.
3. **A download is given up when nothing comes for 25 seconds**, and not after a time for the whole: a workbook may have 256 MiB. Its digest is checked before it is handed to the person, as ever.

## Not in this slice

Loading rows while scrolling. Searching in a frozen result. A bar that shows how far a large job is: the page says that it runs.

## Checked

The page in jsdom against the real Go server: pages by button and by number, a number that is no page, the refusals, the hidden PDF. Task L1 works out every one of its 23,456 rows by itself and holds the first, a middle and the last page and every row, subtotal and total of the workbook to
them. It found that an export through a saved layout and an export of a report refused every large result (fixed, with tests), and the test for that found that the refusal for subtotals was answered as a failure of the server (500) and not as 409.
