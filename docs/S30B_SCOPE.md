# S30-B · Summaries in a report (ADR 0036 decision 7)

2026-12-25. The author of a report puts summaries above its table; the reader sees them, and looks at one in another way without changing the report.

## What

| Part | Content |
|---|---|
| The document | A presentation `{kind: "summary", label, summary}`: the groups and their headings, the metrics with their formats, the row count, the order, the first few, a chart, a footnote. At most eight presentations. |
| The page of a report (`console/assets/summaries.js`, `reports.js`) | Each summary with its name, what it is of, its chart and its table: subtotals, or a cross-tab with one or two rows of headings. The rows stand under them as 明细. |
| 换一种看法 | The reader's own groups, figures, order and chart for one summary. 恢复报表的设置 goes back. |
| The editor (`report-editor.js`) | 汇总: add, move, remove, name, and the same form with headings, formats and the footnote. A report may have summaries and no table of the rows. |

## Decisions of this slice

1. **Looking in another way is nobody else's business.** It is not saved, not even in the browser, and it is gone with the run.
2. **A summary that was turned gets a name that says what it is now** (按服务 × 下单日期), on the page and in the file: the author's name would be wrong over it.
3. **The page believes no answer it did not check**: the snapshot, the shape, exact numbers, and that the lines count every row once.
4. **One refused summary does not take the others with it.** The page asks again without it and says beside it what to choose instead.
5. **Charts**: bars (up to 30 groups), a line (up to 200), a pie (up to eight slices, the others as one), eight series. What is left out is said, and the table under the chart has all of it. A group without a value is a gap and not a zero.
6. **Eight colours for series, in a fixed order**, chosen by calculation so that neighbours differ for people who do not tell red from green or blue from yellow, on the light and on the dark ground. No colour stands alone: a legend or a name is beside it.

## Not in this slice

Opening the rows behind a figure. Saving a reader's own way of looking.

## Checked

In jsdom against the real Go server, with figures added up by hand (`console/dom.test.mjs`, "S30"): the tables, the reader's change and the way back, what the export is asked for, a refusal, eight answers that are wrong in one place each, the editor's document. In Chrome: task S1, and the page at 1440, 768 and 390, light and dark, and in English.
