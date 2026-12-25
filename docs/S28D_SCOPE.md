# S28-D · Making a report, and publishing it, in the console

2026-12-24. The fourth slice of milestone M1 (docs/ADR_0031_THE_REPORT.md decisions 1, 2, 4 and 6, docs/ROADMAP.md). A designer runs a query on the workbench,
presses 存为报表, says what the reader chooses and what the report fixes, makes the table over the data, and saves. A colleague opens it, tries it and
publishes it. Until now this took the API. The ADR's two questions were still the product owner's (answered on 2026-12-25, as recommended); this slice builds on the recommended answers.

## What

| Part | Content |
|---|---|
| 存为报表 | On the workbench's result, for the `designer` role. The query's companies, date and filters become conditions, its sort and columns the report's. |
| `console/assets/report-editor.js` | The editor, `#reports/new` and `#reports/<space>/<id>/edit`: name and place, conditions, order of the rows, table and files, documents. |
| The table on the workbench | 在工作台调整表格 sends the person to the layout designer with the report's table on it; 用到报表 brings it back. |
| The page of a report | For whoever works on it: the version on show, the other one that matters, 编辑, 历史 and 发布 (`versions.js`, the flow of the three designers), withdrawal and deletion. |
| The list | Drafts and unpublished versions are marked for designers and publishers. A reader's list is the published reports, as before. |

## Decisions of this slice

1. **What was asked becomes what is asked.** From a query, the company is a condition without a default, because a default company is rarely the reader's; the
   date is the relative word that means the same day today, or no default; each filter is a condition that starts from its value. Whether a field has a value
   cannot be asked of a reader (the server refuses it), so it starts fixed.
2. **The editor says that a fixed condition is not a permission**, beside the conditions, as the ADR asks.
3. **The table is made where the data is.** The layout designer already does it over real rows. A second designer in the editor would do it blind. While a report's
   table is on the workbench the person's own layout stands aside, untouched, and its save and publish buttons are not offered.
4. **The id of a condition is made once and never shown.** A schedule and a link know a condition by it, so changing the name does not change it.
5. **An unsaved report stays in memory** until it is saved, given up or the person signs out; the list names it. Another 存为报表 waits for it and does not
   replace it without being told to. Nothing is written to the browser's storage.
6. **A version saved elsewhere meanwhile loses nothing here.** The page says so and keeps the changes; saving again makes them the next version, and the other one
   stays in the history.
7. **An older version can be edited into the next one**, by opening it from 历史. Publishing an older version as it is remains the way back.
8. **A report whose dataset version left the catalogue is moved to the one that is there.** Columns that are gone leave the table and are named; a condition the
   version does not publish stays, marked, until the person removes it.
9. **The one who saved a version of the shared space is told before pressing 发布** that somebody else has to. The server decides it in any case, also for whoever
   saved a template version the report pins.

## What it costs

Making a report and having it published: 10 clicks, 3 texts and 2 page switches for two people together (T14, docs/UX_BASELINE_S07.md). Nothing else changed its number.

## Not in this slice

A schedule of a report, `report=` in the embed and the manual's chapter (S28-E). Copying a report. Showing the difference between two versions.

## Checked

DOM, against the real server: a report from a narrowed result, its document compared whole with what was meant, the draft run, a colleague's publication, the reader's
run; every kind of condition, the values the page refuses and the ones the server refuses, each at its condition; the unsaved report that waits, the version saved
elsewhere, signing out; the history, a publication somebody forestalled, withdrawal, deletion; the move to another dataset version and the documents on offer. Real
Chrome: T14; the editor, the workbench with a report's table and the report's page for its designer at 1440, 768 and 390, light and dark (overflow, contrast, the save button in
sight), and the same pages in English.
