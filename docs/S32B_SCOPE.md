# S32-B · Printing in the console, and the first acceptance task of M4 (ADR 0034)

2026-12-24. A person on the floor opens a report, runs it, sees the documents of the run in a list, takes out what they do not want and gets the rest as one PDF, in the order of the run. The server's part is S32-A.

ADR 0034 was `proposed`; the slice went by the recommended answers, which the owner gave on 2026-12-25.

## What

| Part | Content |
|---|---|
| A report's page | 打印单据 under the result, with a button for each document the report lets be printed. It lists the documents with their rows and pages, all chosen: a search, 全选 and 全不选 (of what is found), how many are chosen, 下载打印文件. What cannot be printed stands above the list with its reason. |
| More than one file | When the choice is over what one print may hold (500 documents, 1000 pages, 12 MiB of layout), the page says how many files it takes, makes them one after the other and numbers their names. |
| The editor of reports | 读者可以打印 on each document. A template that shows an issue number, or one of schema 1.x, is refused with the document's name. |
| The task list, the audit | 打印 N 份单据 with the report and its version; 打印单据. |
| The embedded page | The same panel: it is the report's page. |
| Task P1 | The acceptance of printing in the real browser, in CI (docs/UX_BASELINE_S07.md): 300 labels, one taken out, 299 pages of 100 × 100 mm in one PDF. |

## Decisions of this slice

1. **Everything is chosen at first.** A wave is printed whole; taking a few out is the exception.
2. **The page divides, and stops at the first file that fails.** The files before it are on the disk, and the page says so by number. It does not go on: a stack with a gap in the middle is worse than one that ends.
3. **What was asked is held to what comes back.** A job that is not a print of so many documents of this report, a plan whose items are over its own limits or whose key does not fit its fields is a response the page cannot verify, and nothing is offered from it.
4. **A version that is not published shows the button and why it does not work**, so that its author sees what the readers will get.
5. **A file is downloaded and not sent to a printer.** The page asks the person to print at the actual size: a browser's own print dialog fits a label to the paper.

## Also mended

- A task's row in Chinese laid 打开报表 and 原始数据 over one another: a quiet button was two characters wide. It takes the width of its text now, as it did in English.
- After a run that was cancelled or failed, the downloads of the result still on the page stayed switched off.

## Not in this slice

Choosing by a range of places. A saved choice. A print of a run opened from a schedule's list has the same panel, but a schedule prints nothing by itself.

## Checked

- The page in jsdom against the real Go server and Typst: a real print from the list to the file, the task and the audit's event; the search, the choice, three files in order, the second of three refused, a cancellation, a report replaced between, answers that are not this print, five plans that cannot be; a server that does not print; a draft; the editor's mark kept through a save and taken off (`console/dom.test.mjs`, "S32-B").
- In Chrome: task P1; the panel at 1440, 768 and 390, light and dark, without overflow and with its contrast; the same in English; a task's buttons, each as wide as its text.
