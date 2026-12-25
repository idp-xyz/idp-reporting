# S24-B · Batches of issues, on the server (ADR 0025 decisions 7 to 10)

2026-12-24. An issuer who has three hundred delivery notes to issue asks the server what the documents are, issues them one by one under one label, and finds them again by that label. ADR 0025 (accepted by the product owner on 2026-11-11) decided what a batch is: **many ordinary issues and nothing more**. The server
plans, the client paces, and nothing runs for a person who has gone. The console's part is S24-C; prints without a number are S32 (ADR 0034).

The slice was drafted in November on its own branch and brought onto the reports, the values that may be absent (S26-B) and the large results (S29) here.

## What

B1 · **The plan.** `POST /issue-plans` and `POST /team/issue-plans` take a published template version, the caller's snapshot and a selection, exactly one of `{"all": true}`, `{"rows": [...]}` and `{"groups": [[...], ...]}`. The answer is the documents of the selection in the snapshot's order: a row index, or the key values of a group and how many
rows it has. Each is checked as `POST /issues` checks the one it admits, with the same codes, so that what cannot be issued is refused before the product reserves a number. A refusal that belongs to one document says which, by its place in the selection (`item`). The route admits nothing, stores nothing and writes no audit event.

B2 · **The label.** `POST /issues` takes an optional `batch`, an id the client makes once for the batch. It is kept on the job, bound by the Idempotency-Key with the rest of the request, and shown in the issue's views. It is never sent to the source product. One identity has at most 500 issues under one label: the store counts them in the same step as the
admission, so that requests side by side cannot pass the bound. The 501st is `413 BUDGET_EXCEEDED`.

B3 · **The listing.** `GET /issues?batch=…` lists the caller's issues of the label in every state, and `before` pages through them. A label the caller never used is an empty list, whoever else used it.

B4 · **The store.** Migration 022 (`issue_batches`) gives the label a column of its own with a check, and a partial index that serves the count and the listing. `down` is refused while labelled jobs exist: an older server reads them as corrupt.

## Decisions of this slice

- **A key without a value is a document.** The rows whose group field is null are one group (ADR 0028); `null` names it in a selection, and it is not the group of the empty text.
- **A plan of more than 500 is refused with its count**, not cut. A cut list looks complete.
- **A large result cannot be planned**, as it cannot be issued (ADR 0033): `409 RESULT_TOO_LARGE`. A person narrows it with the report's parameters.
- **The label is part of the request's hash only when it is there.** The keys of issues made without one mean what they meant.

## Not in this slice

- The console: 批量出具 and 作废… are S24-C, which also added `issue_until` to the plan's answer.
- An archive of a batch's files, a batch that outlives its snapshot, a scheduled batch: ADR 0025 decision 10.

## Checked

- The plan against `POST /issues` itself: for each refusal the one gives, the other gives the same code and detail; the product is asked no more than an admission asks it (`transport/httpapi/issue_plans_test.go`).
- 468 issues under a label and 64 admissions side by side: exactly 500, on both stores; on PostgreSQL the same label under three identities, each counting its own (`integration/batch_test.go`).
- The migration up, down and up again around rows of every kind; the catalog against `integration/testdata/catalog_022.txt`; the two statements read the index with 30,000 jobs in the table.
