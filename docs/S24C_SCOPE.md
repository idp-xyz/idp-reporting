# S24-C · Cancelling and issuing many, in the console (ADR 0025 decision 11)

2026-12-24. An issuer opens 出具, chooses a published template and gets every document of the frozen data in a list, takes some out and issues the rest at once, each under its own number; later they cancel one that should not stand, with a reason. ADR 0025 was accepted by the product owner on 2026-11-11; the server's parts are S24-A and S24-B. With this slice M4 is complete.

## What

| Part | Content |
|---|---|
| 批量出具… on the issue page | A panel under the form (`console/assets/issue-batch.js`). It asks `POST /issue-plans` for the documents and lists them by their group's values, or by their row and its first columns, with a search, 全选 and 全不选. A template issued by row takes the rows as `1-20, 25`. What cannot be issued stands above with its reason. |
| The run | One `POST /issues` for each document, four on their way at most, each with its own Idempotency-Key and all with one label. The progress (已出具 n / m), a word beside each document (its number, or why not), the minutes the snapshot can still be issued from, 停止. |
| 作废… in the register | On a document that stands, when its product can be asked and the person is an `issuer`. The dialog names the number, the template, the document and the time, says what it does and asks the reason. The row then says 已作废 with the time and the reason, and hands out no file. |
| The register of a batch | 看这一批 on a record that has a label, and after a batch by itself; 显示全部记录 goes back. |
| The server | A plan says until when its documents can be issued (`issue_until`: the end of the product's read, or of the snapshot if that is earlier). |
| Tasks B1, B2 | 批量出具三份 and 作废一份, in the real browser in CI (docs/UX_BASELINE_S07.md). |

## Decisions of this slice

1. **What was issued already is shown and cannot be chosen again.** The page reads the register for this snapshot and template. When there is any, nothing else is ticked: only the person knows which of the others they had left out. A cancelled document can be issued again.
2. **What is left over is remembered for the next snapshot, by its key.** The read of a snapshot lasts minutes; a batch that did not finish needs a new one. The groups not issued are ticked there. A row's place means another row in another snapshot, so a template by row starts with nothing ticked and says why.
3. **A lost answer is asked again with the same key and the same label**, up to five times and again if the person chooses the document anew: it is the same issue if it was one. The page never says 没有出具 of a document it does not know about.
4. **A quota is waited for; a refusal of one document is that document's; any other refusal stops the batch.** Three documents refused one after the other are not about a document, and stop it too.
5. **The page does the work, and says so.** It cannot be closed without the browser asking. Changing the query or the page meanwhile does not disturb it.
6. **A cancellation without an answer is told as what it is**: the document may already be cancelled in the source product, and asking again checks first. The dialog keeps what was written.
7. **A product that cannot be asked gets no button** and one line under the register: cancel it there.
8. **Files are not downloaded by themselves.** Three hundred files at once are of no use in a downloads folder; the register hands out each. An archive is out (ADR 0025 decision 10).

## Also mended

- After freezing again, the issue page forgot the chosen template when there was more than one.

## Not in this slice

作废 in the document studio and on the embedded pages: they show 已作废 and nothing more. Cancelling many at once. An archive of files.

## Checked

- In jsdom against the real Go server and Typst: three rows listed, two issued under one label with a key each, one cancelled, the list and the register after it, the batch opened again; a quota, an answer lost after the server admitted the issue (none is issued twice), a document refused, a stop that leaves the rest ticked, another snapshot; the groups by their keys with one that cannot be issued, a snapshot that ends midway, 812 documents; the four answers of a product that does not cancel; a viewer (`console/dom.test.mjs`, "S24-C").
- `issue_until` against the clock for a working and a kept snapshot (`transport/httpapi/issue_plans_test.go`).
- In Chrome: tasks B1 and B2; the panel, the finished batch, the dialog and the register at 1440, 768 and 390, light and dark, and in English.
