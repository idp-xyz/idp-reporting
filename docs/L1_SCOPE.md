# L1 · The label template and what PHI is sent (ADR 0035)

2026-12-25. The first slice of labels (docs/ADR_0035_LABELS_AND_PHI.md, "Order of work"). Nothing of it can be seen yet: it is the format of a label, what makes one valid, and its conversion into what PHI takes. Publishing is L2 and the canvas is L3. The two conditions of the ADR are met: M0 to M3 are merged (PR #141), and PHI's publication contract is on its main branch. PHI has also deleted its own designer in the meantime, so that until L3 a label can only be written by hand.

## What

| Part | Content |
|---|---|
| `labels/label.go` | The template (schema 1.0, kind `label`): size, resolution, up to 50 declared fields, up to 100 elements; `Decode`, `Validate`, `Canonical`. |
| `labels/parameters.go` | What each type of field takes, and the JSON Schema PHI holds every print to. |
| `labels/publication.go` | PHI's capability list, and `Convert`: the `phi-node-ir/v1` source, its checksum and the schema. |
| `labels/refusal.go` | Why a template is refused and at which element or field; names, never values. |
| `scripts/check_labels_phi.py` | Holds the two sample labels to a running PHI. |

## Decisions of this slice

1. **Lengths are whole tenths of a millimetre**, never floats, and the keys have a fixed order. PHI tells one version from another by a checksum, so the same template must always be the same bytes.
2. **Every value is a text**, numbers too: `"12"` and `"12.50"`. PHI prints a value as it was written. A system that writes twelve as `12.0` would otherwise get a bar code that scans perfectly and says 12.0; this way it is refused and told so.
3. **A value nobody declared is refused.** A system that writes `batchno` for `batch_no` would otherwise get labels without a batch number, and nobody would hear of it.
4. **An optional value may be left out or empty.** A text of nothing prints nothing. A bar code of nothing would have PHI refuse the whole print, so the code is left out by itself.
5. **A condition that PHI would answer wrongly cannot be written.** PHI compares 12.5 and 12.50 as texts, so a decimal has no "equal"; it reads a date as no number, so a date has no "after". A number has at most 15 characters, which is as far as PHI compares exactly; longer ones are identifiers and belong in a text field.
6. **A label prints on every kind of printer PHI has or is refused here.** A template does not say what it will be printed on. A symbology that only one printer language has is not offered.
7. **One field, one line.** A control character in a value is refused, line breaks included: PHI drops the former without a word and does not wrap. An address is several fields. A fixed text may have several lines.

Changed by L3 (docs/L3_SCOPE.md, decision 6): an x or a y may be below zero; what counts is where the turned element is seen.

## Not in this slice

- Sending anything to PHI, storing a label, or an API for it (L2). A canvas and the preview (L3).
- **How wide a text is, and whether a code fits its box with the longest value.** Only PHI knows, and it draws the preview.
- **The white space around a code.** (Closed the same day on PHI's side: PHI now keeps the white space inside the node and refuses a node that is too narrow for the code with it. What follows was true when this slice was written.) PHI makes a code as wide as its box allows, so a short value gets wider bars and needs more white around it than a long one. A code next to a frame can look right in the preview and not scan. The designer cannot know the width beforehand; PHI would have to keep the white space inside the box. Until it does, L3 has to say so where a code is placed.
- PHI's portal builds its form from the names of the fields and does not show their labels yet, nor a date picker for an optional date. That is PHI's to change.

## Checked

- `labels/*_test.go`: each reason for a refusal at the place it names; each element against its node written out by hand; what every type of field takes and does not take; the two samples byte for byte; an image that was deleted or changed; PHI in another version.
- Against PHI Control (main branch of 2026-12-25, standalone, run locally): both samples published, sent again and recognised as the same, drawn for ZPL and TSPL with all values, with the required ones only and with empty ones; missing, empty, undeclared and wrongly typed values refused; PHI's real capability list gives the same bytes as the one of the tests. This run found that PHI enforces the calendar on a date, which made an empty optional date a refusal; the schema now says "empty or a date".
- The drawn labels were read back by a bar code reader in software: Code 128, GS1-128 (as GS1, without the brackets), EAN-13, Code 39, QR and Data Matrix, turned ones included, each with the value that went in.
- **No printer and no scanner was involved.** What the ADR asks for before labels are accepted stays open.
