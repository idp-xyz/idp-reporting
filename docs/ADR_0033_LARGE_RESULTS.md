# ADR 0033 · Results beyond a thousand rows: rows in parts, beside the result and not inside it

Date: 2026-12-24. Status: **accepted** by the product owner on 2026-12-25. It is milestone M3 of docs/ROADMAP.md (S29). On 2026-12-24 the product owner delegated the open decisions ("你作为企业报表专家，你来帮我确定，并完成所有的实现"). By
CODING_STANDARDS.md that starts the work and is not the answer to what is contract-level here, the source protocol and what the platform stores of business data: those are the questions at the end, and the
work went by the recommended answers until the owner gave their own.

## Context

A read is at most 1000 rows and 1 MiB. It was set in S01 so that a result fits one JSON value: the worker holds it in memory, the store keeps it in one column, every reader of a snapshot gets all of it, and its digest is the digest of the
whole. A detail report of a month, or the lines of a wave of pick lists, does not fit. Today it fails, and the page says which parameter would narrow it (ADR 0031).

What stands in the way, piece by piece:

- **The protocol**: "The whole read is at most 1000 rows and 1 MiB", pages of at most 100 rows (docs/SOURCE_HTTP_PROTOCOL.md). A source is entitled to refuse more, and its totals are promised for that size.
- **The worker**: a job has 20 seconds and a lease of 30 that nothing renews. After every page the whole result so far is encoded again to measure it.
- **The store**: a snapshot is one `jsonb` value, read whole to show a page of 100 rows.
- **The file**: a workbook is built in memory, at most 8 MiB, stored in one value or one object, and read whole before the first byte is sent.
- **Everything that reads a snapshot** (dashboards, document templates, issues, the PDF) takes its rows as a list in memory, and for good reason: none of them is meant for a hundred thousand rows.

## Decision

1. **A large result is another form of the same result, and only for a dataset that says so.** A dataset declares `max_rows`, 1001 to 1,000,000: how many rows a read of it may have. Without it nothing changes, to the byte: 1000 rows, 1 MiB, one value.
   With it, a read of up to 1000 rows and 1 MiB still becomes the small form, so that whatever works on a small result works on a small answer of a large dataset.
2. **The rows of a large result are in parts.** A part is up to 1000 consecutive rows, compressed, in a table of its own (`asset_parts`). The snapshot keeps the columns, the totals, the evidence and, for every part in order, how many
   rows it has and the SHA-256 of what it says. The digest of the snapshot covers that list, so it still stands for every value of every row; a page is served from the one or two parts it lies in, each held to its digest first. At most 1 GiB of rows
   as JSON in one result.
3. **Nothing sees a large result as an empty one.** The one way to read a snapshot inside the platform answers a large one with a refusal (`RESULT_TOO_LARGE`, 409) and only what was written for parts asks for it otherwise: the pages of rows and the workbook.
   A dashboard, a document, an issue and the PDF refuse, and say what to do: narrow the report, or take the workbook.
4. **A job may take as long as its read lasts, as long as it goes forward.** Storing a part, and work on a file every few seconds, renews the lease, fenced by the claim. A worker that dies, or a source that stops answering for 20 seconds, loses the job as today. A
   job that is cancelled stops at its next part. Of a server's workers at least one stays free for small jobs whenever there are two or more.
5. **The protocol gains one optional field and a larger page** (a minor revision). A dataset may declare `max_rows`; for such a dataset the platform asks for pages of up to 1000 rows, still at most 1 MiB, and a page may have fewer than were asked for. The
   totals are of the whole read, the same on every page, as ever. A source that declares nothing answers as before.
6. **The page of a report shows any page of the result.** The rows route takes the number of the first row beside its cursor. Rows are in the order of the read; sorting is part of the question, not of the page.
7. **The workbook is written row by row**, into parts of its own of 4 MiB, and sent part by part, each held to its digest before it is sent. At most 256 MiB, and what a workbook can hold: 1,048,575 rows under its headings.
   The parts are in the platform's database whether or not there is an object store: they end with the read, and a store that answers part by part under one lease is not what every deployment has. Subtotals are written as the rows come, so they
   need the rows in the order of their column: the first sort of the question, or the file is refused (`SUBTOTAL_NEEDS_ORDER`, 409). A download has 20 seconds for every 256 KiB and an hour in all.
   Up to 1000 rows the file is what it was, to the byte. The PDF stays at 1000 rows: nobody prints a hundred thousand.
8. **A preview does not read everything.** For a large dataset it takes the first rows and the totals, and says that there are more.
9. **How long, and how much.** A large result lives exactly as long as a small one would (ADR 0026): a working snapshot ends with its read. Its parts carry that time themselves and are removed by the sweep once it is over, whether or not the
   result was ever finished. A new quota, `stored_rows` (5,000,000), bounds what one identity holds in parts at once: the rows of results, of files and of the reads of decision 10. It is asked before a large read is made, and what is on
   its way is not counted, so a person can end a little above it.
10. **Sources the platform reads itself** (ADR 0032) take `max_rows` in the definition, up to 100,000, with at most 2,000,000 cells and 64 MiB of text. The read is still frozen in the platform before the first page: one statement, in the request that asks. Its rows are
   checked, put into the platform's order and added up in memory, as those of a small read are, and then kept in parts; that is why the bound is a tenth of decision 1's. A server makes at most two such reads of a connection at once, and a third waits five
   seconds. An API's answer (8 MiB) and a kept table (10,000 rows) have their own bounds and stay below them. More than that is for a source that implements the protocol.

## Alternatives

- **One row of the store for each row of the result.** A million rows with their indexes and row-level policies for something that is read in blocks and thrown away after a quarter of an hour.
- **The rows as files in the object store.** Not every deployment has one, and a page would be a request to it. The parts can move there later: a part is read by its number and its digest.
- **No copy: ask the source for each page.** The read ends after 15 minutes, a scheduled result is opened the next morning, and what a file was made from could not be shown.
- **Raise the constants.** 100,000 rows as one JSON value is some 50 MB decoded for every page anybody looks at.
- **CSV beside the workbook.** Easy to write now, and nobody has asked; a system that wants rows should be given a dataset, not a file.

## Slices

| Slice | What |
|---|---|
| S29-A | `max_rows`, the protocol's revision and its checker; parts in both stores; the worker; pages by row number; the preview; the refusals |
| S29-B | The workbook in parts, its storage and its download |
| S29-C | The sources the platform reads itself |
| S29-D | The console: a pager, what the page says of a large result; the acceptance task in the browser; the measurements for docs/CAPACITY.md |

M3 is accepted when this passes in the real browser in CI: a reader opens a published detail report whose result has more than a thousand rows, goes to a page in the middle and to the last one, and takes the whole workbook, whose rows and
totals are the source's.

## Consequences

- A source has to say how large its reads may be, and to keep a read's order and rows stable over thousands of pages. `reporting-source-check` checks what it can: that the pages of a large read end, and that their rows are as many as declared at most.
- The store holds more for a while: a million rows of seven columns are 21 MB there and their workbook 57 MB (docs/CAPACITY.md "Large results"). The backup of a quarter of an hour ago has them too.
- What M4 prints in batches and what M5 groups starts from parts.

## Questions for the product owner

1. **How large may one result be?** ADR 0030 question 1. Recommended: 1,000,000 rows.
2. **May the platform keep a large result as long as a small one**, up to `stored_rows` for each person? Recommended: yes. It is the same data for the same time, only more of it.
3. **May the protocol take the new field `max_rows` before a real source implements it?** Recommended: yes. It is optional, and ADR 0030 decision 3 accepted that S29 may have to change once Parcel implements the protocol.

## The owner's answers (2026-12-25)

The owner was shown each question with its recommended answer and agreed to all of them, as recommended.

1. One result may be 1,000,000 rows (ADR 0030 question 1).
2. A large result is kept as long as a small one, up to `stored_rows` for each person.
3. The protocol has the optional field `max_rows` before a real source implements it.
