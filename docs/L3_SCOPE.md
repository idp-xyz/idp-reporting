# L3 · The label canvas (ADR 0035)

> Changed by L4 (docs/L4_SCOPE.md, ADR 0037): a label is printed from here, also before it is published, and its name can always be changed (decision 10).

2026-12-25. The third and last slice of labels. A label is designed on the page: nobody writes a file by hand any more. PHI draws it while it is being changed, so what a designer approves is what the printer gets.

## What a person can do

"新建标签" asks for a name, the size of the label stock and the resolution of the printer, and opens the canvas. Texts, bar codes, 2D codes, images, lines and frames are put on the label, moved and resized with the mouse, with the arrow keys or by typing millimetres, and turned by quarter circles. The fields a print needs are declared there, and an element shows a field or a fixed text. An element may be printed only when a condition holds. Everything can be undone. "编辑" opens a saved version; a file that was uploaded can be opened there too. Saving and publishing are as in L2.

## What

| Part | Content |
|---|---|
| `console/assets/label-editor.js` | `reportingLabelModel`: what the canvas computes (places, moves, turns, sizes, the values a label is drawn with), without a page. `createReportingLabelEditor`: the canvas and its panels. |
| `console/assets/labels.js` | The way into the canvas and back, and the line about unsaved work. |
| `labels/image.go`, `storage/*/labels.go`, migration 026 | The images of labels. |
| `transport/httpapi/label_images.go` | `/labels/images` (docs/API.md "Labels"). |
| `labels/editor_test.go` | Holds the limits the canvas knows (`RULES`) to what the server accepts. |

## Decisions of this slice

1. **PHI's picture is the canvas.** The page draws an element itself only from the moment it is changed until PHI has drawn it, in blue, and the line below says that this is a sketch. It does not try to look like PHI: how wide a code is printed depends on the printer's dots, and a second renderer that is nearly right would be believed.
2. **PHI is asked after a fifth of a second without a change, one picture at a time, and always for the newest state.** Whoever types or drags does not make a queue. An empty label is not sent.
3. **What cannot be printed is said while it is drawn**, at the element, in the console's words where the case is known (a code that does not fit, one that goes over the edge), with PHI's own words below. A label with such a fault can be saved, because work must not be lost; it cannot be published.
4. **The label can be drawn with its longest values.** A label that looks right with "A-1" fails on the floor with twenty characters. The values repeat the sample's own characters, so a code for digits is not given letters; a code of a fixed length keeps its sample.
5. **There is no list of codes here.** The canvas offers what PHI lists for every printer language it has. It has readable names and a hint for the codes it knows; one it does not know is offered under PHI's name with PHI's description.
6. **An x or a y may be below zero.** A place is that of the element before it is turned about its middle, as in PHI. A text 36 mm long and 12 mm high that stands upright at the left edge has its own corner 10 mm beside the label. L1 refused that, and such a text could not reach the edge. What is refused now is an element that is *seen* outside. The page shows and takes the place that is seen.
7. **Images of labels are the tenant's, are kept once, and are not the images of the document templates.** Those are one person's, sixteen of them; a label belongs to everybody in the tenant. An image is found by the digest of its content, so uploading the logo again adds nothing. There are at most 200. An image cannot be deleted while any version of a label shows it, because an old version may be published again. A label names an image by id and digest, and is refused when the bytes are not those.
8. **The page does not decide conditions.** An element with one has a dashed outline whether it is printed with the present values or not; the picture shows what PHI does.
9. **One label is unsaved at a time, and only in the page's memory.** Somebody can look at other pages and come back; closing the page asks first; signing out drops it. When somebody else saved meanwhile, the work stays on the page and the person decides whether to save it as the version after that.
10. **The name is fixed once PHI has the label**, because it is PHI's name for it too.

## Not in this slice

- Several elements selected at once, and with them aligning and spacing buttons. Snapping to edges and middles covers the common case.
- A new label from an existing one. Downloading its file and uploading it does that.
- Text that wraps or shrinks. PHI does neither; the longest value shows whether the box is enough.
- Tables on labels, slanted lines, white on black.
- A test print from here. PHI's portal prints a published label.
- The sites a tenant may print at (L2_SCOPE.md).

## Checked

- What the canvas computes, with expected numbers written out, and thousands of random moves, turns and changes of size after which every element lies on the label in whole tenths of a millimetre.
- The limits and the operators of conditions the canvas offers, against the server's own validation, one beyond each limit included.
- The page in jsdom against the demo's server and the stand-in for PHI: a label designed from nothing and the template that was saved, key for key; mouse, keys and focus; one request at a time; a refusal at its element; PHI away and back; unsaved work, a colleague's version in between; images; no Chinese left in English.
- In a real browser (the CI job "browser") from 1440 to 390 pixels, light and dark: PHI's picture lies exactly on the paper, an element comes to lie where the mouse lets it go, nothing is wider than the page, every text can be read.
- The store of images by one contract, in memory and in PostgreSQL, also as the application role under row-level security; uploads and deletions at the same time; migration 026 up, down and up again.
- **Against PHI Control** (its main branch of 2026-12-25, standalone, on this machine): both sample labels, the one with a place below zero included, published and drawn for ZPL and TSPL; and a label designed on the canvas with fields, a bar code, a QR code, an uploaded image, a condition and a turned element at the edge, saved and published from there. With this platform stopped, PHI then took print jobs for it and made the ZPL and the TSPL; a job without a required value, with an undeclared one or with one that is too long was refused.
- **No printer and no scanner was involved.** What the ADR asks for before labels are accepted stays open: a label printed on a ZPL and on a TSPL printer, every code read back, and the same with this platform stopped.
