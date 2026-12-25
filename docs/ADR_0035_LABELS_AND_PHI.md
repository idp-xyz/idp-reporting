# ADR 0035 · Labels are designed here and printed by PHI

Date: 2026-12-24. Status: **accepted** 2026-12-24. On that day the product owner proposed that PHI (the printing
product, repository idp-phi) give up its own designer because this platform has one, was given seven requirements this platform would
have to meet and one question, whether to unfreeze the designer for labels only, and answered "同意". Decisions 1 and 2 and the
exception to the freeze are therefore the owner's. Three questions were left over. The same day the owner answered "按你的建议全部完成",
which starts the work and settles the order of work (question 3). What is stored where and who may do what were then put to the owner
one by one, because CODING_STANDARDS.md does not let a general delegation answer those. The owner answered both, each time differently
from the recommendation (questions 1 and 2). The rest of this ADR is Engineering's.
It amends ADR 0030 decision 5 (the freeze) for labels alone. PHI's side is ADR-FUS-013 in idp-phi, still proposed.

The number 0034 is left for M4's own ADR, which docs/ROADMAP.md announces and which may be under way in another working tree.

## Context

**Two designers exist for one job.** PHI Studio designs labels and publishes them to PHI Control, which prints them. This platform's
product definition promises labels as well (docs/PRODUCT.md, scenario 4), and its schema 2.x has four label presets. Two designers
mean two authorities for one template.

**What a 2.x label is today.** A PDF page of one of four fixed sizes, bound to a dataset, carrying either the preview banner or the
stamp of an issue. Its codes are Code 128 and QR. Its elements have no rotation and no condition. That serves a formal document that
happens to be label-sized. It does not serve a box label printed four hundred times a morning from the warehouse system's own data.

**What PHI already has.** A boundary that accepts a published, immutable template version with a parameter schema and a checksum, and
compiles it to the printer's language at the moment of printing. Its portal and its integration runtime print by template id. Studio
is the only publisher so far. If this platform publishes to the same boundary, everything behind it stays as it is.

## Decision

1. **PHI prints; this platform designs** (the owner). This platform never talks to a printer, keeps no printer list and no print
   queue, pairs no device, and writes no ZPL, TSPL or ESC/POS. PHI owns routing, execution, evidence and reprints.
2. **Two ways to PHI** (the owner).

   | | What goes | When | Who starts a print |
   |---|---|---|---|
   | A label | a template version, no business data | once, when it is published | the business system, PHI's portal or its integration runtime, with the values |
   | A document | a finished PDF | at every print | a person here |

   A published label prints while this platform is down. A label does not go as a PDF: the printer's own bar codes are faster and
   sharper, and the floor must not wait for a render here.
3. **A label template is its own kind, not a 2.x preset.** Schema 2.x is a banded PDF over a dataset, with a strip for banner and
   stamp; loosening it for labels would weaken what the formal file relies on. A label template has a size, a resolution, declared
   fields, sample values and elements. It has **no dataset, no group, no banner and no stamp**. The four label presets of 2.x stay for
   formal documents.
4. **Declared fields.** Each field has a name, a label, a type (text, integer, decimal, date), whether it is required, a length bound
   and one sample value. The parameter schema sent to PHI (JSON Schema) is generated from this list and from nothing else, so what the
   designer declared is what PHI enforces. A sample value is typed by the designer and is never copied from a snapshot.
5. **The canvas for labels.**
   - Width and height in millimetres, free within PHI's bounds; resolution 203, 300 or 600 dpi.
   - Elements: text, bar code, two-dimensional code, image, line, rectangle.
   - Rotation by 0, 90, 180 or 270 degrees.
   - One condition per element (a field compared with a value) that decides whether it prints.
   - The symbologies are **those PHI declares it prints**, read from PHI's capability list and not kept as a second list here. Wanted
     first: Code 128, GS1-128, EAN-13, EAN-8, UPC-A, ITF-14, Code 39, QR and Data Matrix.
   - What the printer cannot do is refused at publication, naming the element. Nothing is replaced by something similar, as ADR 0005
     has it for documents.
6. **Published through PHI's contract.** The label is converted to `phi-node-ir/v1` (its unit is 0.01 mm) and sent with the version
   number, the parameter schema and the SHA-256 of the source.
   - Only a version published here is sent, and not a second time approved in PHI. Who publishes is question 2.
   - Publication here and the message to PHI are recorded in one step and delivered afterwards, with retries. Sending the same version
     again is harmless.
   - The template centre shows for each version: waiting, in PHI, or refused with PHI's reason. "Published" is not shown as "printable"
     until PHI has it.
   - PHI answering that the version exists with another checksum is an integrity failure. It is shown and never overwritten.
   - Withdrawing a version here withdraws it in PHI; jobs already accepted finish.
7. **PHI draws the label's preview.** The canvas is a sketch; the picture a designer approves comes from PHI's compiler. While PHI does
   not answer, there is no preview and no publication, and the page says why.
8. **A document is one print job.** The PDF goes to `POST /v1/jobs` as bytes with its size, its site, its number of copies and the
   business reference of the document.
   - One document, one job. Hundreds of documents are never merged into one PDF: when a print breaks off, nobody could say which came out.
   - The idempotency key is made once per intent to print and kept. After a timeout the same request goes again under the same key.
   - `OUTCOME_UNKNOWN` is shown as PHI says it, with the way to PHI's page. This platform does not print again under a new key by itself.
   - The job is sent with `options.delete_document_after_print`: PHI deletes the PDF when the job is closed (question 1) and cannot reprint
     it. Printing it again is a new hand-over from here, started by a person, with the checks of a download run again and a key of its own.
   - A document that is neither a preview nor an issue is M4's to define (ADR 0030, consequences). Until then only issued files go this way.
   - Handing a PDF to PHI is a disclosure: the checks of a download run immediately before it (ADR 0026 decision 4).
9. **The connection is the operator's.** PHI's address, the name of the environment variable that holds its key, the PHI tenant of each
   tenant and the sites it may print at are in the server's configuration. The rules of the webhook deliverer hold: https, no redirect
   followed, bounded answers, and no key, address or content in a log. A deployment without PHI has no label designer and says so.

**Not here**: receipts (PHI has no designer format for them either), RFID, tables on labels, serial numbers made by this platform, and
importing templates from PHI Studio. The browser's own print dialog stays what it is and leaves no record in PHI.

## What must exist in PHI first

ADR-FUS-013 lists PHI's own gaps. Four of them stand before work here. Whether they are closed is recorded in PHI's traceability matrix
(FUS-067 and FUS-068) and not here:

| PHI | Why it blocks |
|---|---|
| One publication contract, in its OpenAPI, with fixtures (P-1) | The published schema and the handler disagreed on field names; a client written from the schema was refused |
| A machine-readable capability list (P-6) | Decision 5 takes the symbologies from it |
| Unknown bar codes are refused, not printed as Code 128 or QR (P-2) | Otherwise a wrong label would look like a success |
| A preview of an unpublished draft (P-5) | Decision 7 |

## Order of work

| | What a person can do | Needs |
|---|---|---|
| L1 | Nothing visible: the label schema, its validation, the conversion to `phi-node-ir/v1`, held to PHI's fixtures | P-1 |
| L2 | Publish a label and see it arrive in PHI | L1, question 2 |
| L3 | Design a label on the canvas and see PHI's preview | L1, P-2, P-5, P-6 |
| M4 | Print documents through PHI | M4's own ADR, question 1 |

Accepted when a label designed here is printed by PHI's portal on a ZPL and on a TSPL printer, a scanner reads every code back as the
value that went in, and the same label still prints with this platform stopped.

## Consequences

- PHI Studio can be retired. Until then two designers exist, and Studio is frozen on PHI's side.
- This platform gains a second kind of template that shares the template centre, versions and approval with 2.x, and not its layout rules.
- For the first time a template leaves this platform. The outbound call is new surface for docs/SECURITY_REVIEW.md.
- Labels never pass through this platform when they print, so it cannot say how many were printed. PHI can.
- A customer who uses this platform without PHI has no labels beyond the four 2.x presets.

Note, 2026-12-25. PHI's side is no longer proposed: the product owner accepted ADR-FUS-013 and had PHI Studio deleted at once instead of
frozen until labels can be designed here. The four gaps under "What must exist in PHI first" are closed on PHI's main branch. There are
therefore not two designers for a while but none: until L3 a label can only be written by hand.

Note, 2026-12-25 (L2, docs/L2_SCOPE.md). The states of decision 6 are on a page of the labels' own and not in the template centre, which finds a
template by its dataset and kind; a label has neither. The sites of decision 9 are not in the configuration yet: a label names none, and M4,
which hands documents over to be printed, is the first to need them.

Note, 2026-12-25 (L3, docs/L3_SCOPE.md). Labels can be designed here. All three slices are done; the acceptance above, on real printers and with a
scanner, is not.

Note, 2026-12-25 (L4, ADR 0037, proposed). Labels are printed from here, and PHI is handed the label with every print instead of keeping it. That changes decision 1 (this platform shows PHI's
printers and hands prints over; it still talks to no printer and keeps no queue), the first row of decision 2, decision 6 (nothing is sent at a publication) and decision 9 (the sites are in
the configuration). The last words of "Accepted when", that a label prints with this platform stopped, and the consequence that this platform cannot say how many were printed no longer hold.

## Rejected

- **Labels as PDF through M4.** No new contract, but every label would need this platform online, the batch limits of M4 would become
  the floor's limits, and the printer's own bar codes would be lost.
- **Extending schema 2.x.** See decision 3.
- **Writing ZPL here.** Changing a printer would mean changing a template.
- **Keeping PHI Studio for labels.** Two designers and two approvals for good.

## Questions the product owner answered

1. **Who keeps the PDF that was handed to PHI, and for how long?** Answered 2026-12-24: **PHI deletes it when printing ends**
   ("打印结束就删除"). Recommended had been that PHI keeps it under the deployment's retention. PHI holds the PDF from the hand-over until its
   job is closed, whatever the outcome, and nothing afterwards, neither centrally nor at the printing site. This platform records who
   handed over what, when, its SHA-256 and PHI's job id, and keeps no copy of its own. The price is known: PHI cannot reprint, and a
   printed sheet can be compared with nothing but the SHA-256.
2. **Who may design and publish a label?** Answered 2026-12-24: **one person may do both** ("一个人可以全做"). Recommended had been a second
   person, as for the tenant's shared designs. Whoever holds `designer` and `publisher` may publish a label they saved themselves. For
   labels, and for nothing else, this sets aside the rule of ADR 0018 that a version in the shared space is published by a publisher who
   did not save it. Each version still records who saved it and who published it. Nobody checks a label before it reaches the floor, so
   the publish step shows PHI's preview of exactly what will be printed. The answer says nothing of a person's own space; Engineering
   keeps labels in the tenant's shared space, because a printing template that colleagues cannot see could not be corrected by them.
3. **When?** Answered as recommended (2026-12-24): beside the main line, as MR is, starting when what is finished of M0 to M3 has been
   merged and PHI's P-1 is done. It reads no data and depends on none of M1 to M3. M4 keeps its place.
