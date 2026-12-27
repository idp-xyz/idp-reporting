# L4 · Labels are printed from here (ADR 0038)

2026-12-25. The fourth slice of labels. A person opens a label, fills it in, chooses a printer and prints. The label goes to PHI together with its values, for this one print; PHI
keeps no label any more, and "published" means that it can be printed.

## What a person can do

The page 标签 has 打印 beside every published label. It opens the label with a field for each value, the printers of the tenant's sites and the number of copies. PHI's picture stands
beside it, first with the sample values, then with what is typed. After 打印 the line below the button says what became of it, and the list under it what became of the latest prints of
this label, whoever printed. A designer can print one copy of a version before publishing it. Somebody who may only read comes straight to the print by the label's name.

## What

| Part | Content |
|---|---|
| `labels/print.go` | What a print is, the check of its values, the choice of the printer. |
| `labels/phi/phi.go` | PHI's printers, a print, the prints of a label. |
| `transport/httpapi/label_prints.go` | `/labels/printers` and `/labels/{id}/prints` (docs/API.md "Labels"). |
| `console/assets/label-print.js` | The page of a print. |
| `phi.tenants[].sites` | Where a tenant may print. |
| Migration 028 | The audit's action `label.print`. No table and no column. |
| Gone | The sender in `labels/phi.go` and `server/labels.go`, the states `waiting`, `in_phi` and `withdrawing`, the metric `reporting_label_messages_total`, the log events `label_message` and `labels_failed`. |

`label_messages` stays: it holds what was converted when a version was published, which is what every print sends.

## Decisions of this slice

1. **The values are checked here first**, by the rules PHI is given, so that a mistake is said at its field in this platform's words. PHI checks again.
2. **The key of a print** is made from the label, the person and the client's `Idempotency-Key`, so the same request is one print, and two people's never are. The page keeps its key until
   there is a definite answer: after a lost answer, pressing 打印 again prints once.
3. **Enter goes to the next field and never prints.** A scanner ends every code with Enter. After a print the first field has the focus and its text is selected, so the next carton is
   scanned over the last.
4. **The printer is remembered while the page is open**, in memory only, as everything the console knows.
5. **Printers that are not ready are listed apart** and can be chosen: "没有联机" says that the print will wait there. Whether the printer itself is switched on, PHI does not know either.
6. **PHI does not know what every printer speaks.** The page then asks for the language, and warns that an office printer would print pages of code.
7. **At most 500 copies a print**, so that a slip of a finger does not empty a roll.
8. **The list of prints has no values and no names.** It is for everybody who may see the label. The page writes the values beside the prints it made itself, for as long as it is open.
9. **A version from before that PHI had refused** counts as never published and can be published again.

## Checked

- The values against PHI's own rules, case by case; the client against a PHI that refuses, is late, loses the answer, answers for another key or lists printers of other sites; routes, roles and
  the audit; the store in memory and in PostgreSQL, also under row-level security; migration 028 up, down and up again with its catalogue.
- The page in jsdom against the demo's server and the stand-in for PHI: scanner and keyboard, a wrong value at its field, a lost answer, a double click, no printer, a printer nobody can
  reach, PHI away, a reader, a draft, English. And in a real browser from 1440 to 390 pixels, light and dark.
- **Against PHI Control on this machine**: `scripts/check_labels_phi.py`; four labels published and printed from the page on printers of two sites, stopped and lost answers included.
- **No printer and no scanner was involved.** PHI's printers were simulated by a program that speaks as its agent does. What ADR 0035 asks for before labels are accepted stays open.
