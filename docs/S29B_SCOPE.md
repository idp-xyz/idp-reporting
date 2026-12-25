# S29-B · The workbook of a large result

2026-12-24. The second slice of milestone M3 (docs/ADR_0033_LARGE_RESULTS.md decision 7). A result of more than 1000 rows is exported whole, as XLSX.

## What

| Part | Content |
|---|---|
| `export/xlsx/large.go` | The writer that takes the rows as they come. It shares columns, formats, subtotals, totals and metadata with the writer of small results (`export/present`). |
| `reporting/parts.go` | The file in parts of 4 MiB, at most 256 MiB, each with its SHA-256; the artifact has the digest of the whole file. |
| `GET /artifacts/{id}/content` | Sends part by part, each held to its digest before it is sent. |
| `SUBTOTAL_NEEDS_ORDER` (409) | Subtotals by a column that is not the first sort of the question. |

## Decisions of this slice

1. **The parts are in the platform's database, also where there is an object store.** The decision in ADR 0033 first said objects. The parts end with the read, they are stored under the claim of the job in the transaction that renews its lease, and one place needs one
   sweep. The operator plans the database for them (docs/OPERATIONS.md "Large results").
2. **Subtotals need the rows in order.** The writer does not hold the rows, so it closes a group when the next one begins. In another order the same day would have several subtotals; the export is refused at the request, not after a minute.
3. **A file that is broken on the way is not a whole file.** The length is said first and the connection ends before it when a part is not what it was, so no browser keeps the rest as a finished download.
4. **A slow reader has time.** 20 seconds for every 256 KiB, and an hour in all.
5. **Up to 1000 rows nothing changed**: the file is the one the writer made before, to the byte.
6. **No PDF.** It is refused at the request with `RESULT_TOO_LARGE`.

## Not in this slice

CSV. A PDF of more than 1000 rows. Resuming a download. Several sheets for more than 1,048,575 rows: a result has at most a million.

## Checked

Workbooks of small results against the earlier writer, byte for byte. Large ones read back by another library, row by row, with subtotals and totals worked out by the test. A part that is changed, missing or of another file. The three ways to an export: of a result, through a saved
layout, and of a report. The last two asked for the small form of the snapshot until the acceptance task of S29-D found it.
