# L2 · Publishing labels to PHI (ADR 0035)

> Changed by L4 (docs/L4_SCOPE.md, ADR 0037): PHI is handed a label with every print and keeps none. What stands below about sending a publication, its states and its name in PHI describes L2 as it was.

2026-12-25. The second slice of labels. A label is kept here in versions; a version is published, and PHI has it a moment later and prints it for the systems that ask PHI, also while this platform is down. The canvas came with L3 (docs/L3_SCOPE.md); what follows is this slice as it was, when a label was written by hand and given to the page as a file.

## What a person can do

On the page 标签 (its own entry in the navigation): give the page a label file, see it as PHI will print it, with the sample values or with others and for each kind of printer, save it, publish it, and see whether PHI has it. A later file becomes the next version. A version is withdrawn when it must not be printed any more.

## What

| Part | Content |
|---|---|
| `labels/store.go`, `storage/memory/labels.go`, `storage/postgres/labels.go`, migration 025 | Labels, their versions, their releases, and what PHI is to be told of each version. |
| `labels/phi.go`, `labels/phi/` | What is asked of PHI, the client that asks it, and the sender. |
| `transport/httpapi/labels.go` | `/labels` (docs/API.md "Labels"). |
| `server/labels.go`, the section `phi` of the configuration | Composition, the sending loop, the log, the metric, `check-connections`. |
| `console/assets/labels.js` | The page. |
| `reporting-demo -phi URL` | The demo with a PHI on this machine. |
| `scripts/phi_stand_in.mjs` | A stand-in for PHI for the tests of the page. It is not PHI: its picture is the same whatever the label says. |

## Decisions of this slice

1. **A label is the tenant's.** It is in the shared space from its first version; there are no private labels. The names are PHI's namespace, one per tenant, and two people's private labels of one name could not both be published.
2. **One person may do all of it** (the owner's answer to question 2 of the ADR). Whoever saved a version may publish it; the record says who did each. Saving needs `designer`, releasing `publisher`. This sets the second person of ADR 0018 aside for labels and for nothing else.
3. **The release and the message to PHI are one row in one transaction.** There is one message for each version, holding the last thing asked. A withdrawal takes the place of the publication it takes back, so it can never overtake it or be overtaken.
4. **A message is never given up.** It is sent again after 10 seconds, then twice as long each time up to 10 minutes. A published label is wanted in PHI however long PHI was away, and a withdrawn one must not stay printable because a counter ran out.
5. **PHI draws the version before it is published**, with its sample values and for every kind of printer it has. What it will not print is so refused to the person who publishes, with PHI's words, and not a moment later in a list. PHI checks again when it takes the version.
6. **While PHI does not answer nothing is published**, and there is no picture. Saving goes on, and so does withdrawing: that a label must stop is recorded now and told as soon as PHI answers.
7. **"In PHI" is said only when PHI said so**, with the same number and the same checksum. Until then the page says that it cannot be printed yet.
8. **Something else under the number or the name in PHI is an error that stays an error.** It is shown with PHI's words; nothing there is overwritten and nothing is sent again by itself.
9. **A version is withdrawn for good.** PHI does not take the number again. The same label saved once more is a new version.
10. **A version that PHI refused may be published again**, because the reason may have been the name or a limit that has changed.
11. **A label PHI has cannot be deleted**: withdraw its versions first.
12. **A page of its own.** The ADR speaks of the template centre. A template there belongs to a dataset, a kind of document and a pack of samples, and the centre finds it by these; a label has none of them. The states the ADR asks for are the same.
13. **What is sent is kept as it was converted** until the version is withdrawn or refused, so that sending again sends the same bytes, whatever a later version of this program would make of the template.

## Not in this slice

- **The canvas** (L3), and with it images on labels: the template and the conversion know them and there is no page or route to give one. A label with an image is refused with `IMAGE`.
- **The sites a tenant may print at** (ADR 0035 decision 9). A label is published for the tenant and names no site; the list is needed when this platform hands a document over to be printed, which is M4.
- The user manual (docs/manual): the way of working changes with the canvas, so the chapter comes with it.
- Approval by a second person. It can be asked for later by an option; nothing in the store stands against it.

## Checked

- The store by one contract, in memory and in PostgreSQL, the latter also as the application role under row-level security; two senders and a lease that runs out; migration 025 up, down and up again, with its catalogue.
- The client against servers that refuse, redirect, answer something else, too much, too late or for another version. The routes, the roles and the sending loop, a drain included. The page in jsdom against the demo's server and the stand-in for PHI, in Chinese and in English; and in a real browser (the CI job "browser"), from 1440 to 390 pixels, light and dark: nothing wider than the page, every text readable, no control cut off in English, the picture in its own proportions.
- **Against PHI Control** (its main branch of 2026-12-25, standalone, on this machine): published and found there with the same checksum; a second version beside the first; a bar code that does not fit refused in PHI's words before anything was recorded; a name another label has, and a version PHI had with other content, refused and left as they were; PHI stopped: no picture, no publication, a withdrawal recorded and waiting; PHI started again: withdrawn there without anybody doing anything.
- **No printer and no scanner was involved.** What the ADR asks for before labels are accepted stays open: a label printed on a ZPL and on a TSPL printer, every code read back, and the same with this platform stopped.
