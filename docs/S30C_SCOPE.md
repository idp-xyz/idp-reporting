# S30-C · Summaries in the workbook and the PDF (ADR 0036 decision 8)

2026-12-25. The files of a run have its summaries. What a schedule delivers has them too: it is the same export.

## What

| Part | Content |
|---|---|
| Workbook | A sheet for each summary before the sheet of the rows: title, what it is of, headings, groups, subtotals, total, footnote, and the program's own chart over the cells. `Metadata` has a row `summary_<n>` for each. |
| PDF | The summaries before the rows, which then stand under 明细. A cross-tab that is wider than the page goes on under itself, a few groups at a time, with the names of the lines in front every time. |
| PDF of a large result | The summaries alone, and a line that says where the rows are. A large result without summaries has no PDF, as before. |
| `POST /reports/{id}/exports` | `summaries`: those of the page, in place of the report's (docs/API.md). |

## Decisions of this slice

1. **A figure is a number in a cell when a spreadsheet shows every digit of it, and a text otherwise.** A spreadsheet shows fifteen digits and zeros for the rest: 1234567890123456 would read …450.
2. **A PDF has at most 2,000 lines in one summary and 40,000 figures in all**; a workbook has every group, up to a million figures. More is refused before anything is rendered.
3. **No charts in the PDF.** The figures are there; a drawing in Typst is a slice of its own if somebody asks for it.
4. **The same export is the same bytes**, with a chart too.

## Checked

The workbook read back cell by cell, small and large, with the figures worked out in the test; sixteen digits; names that a sheet may not have, or twice; two exports of one run compared as bytes. The PDFs through the real Typst: the texts, the parts of a wide cross-tab, the large result; and looked at as pictures.
