# S25-D · The documents of the kept results

2026-12-24. The last slice of ADR 0026 (docs/ADR_0026_RESULT_LIFETIME.md). S25-A to S25-C changed how long a result lives and how it is
authorized; each changed only the sentences it needed. This slice makes the documents say the whole of it. No code, no migration, no change
of the API or the protocol.

## What

| Document | Change |
|---|---|
| docs/API.md, "Retention" | Rewritten: the four results and their times, that every read asks the product, and what the API answers while a result lasts, after its end and after the sweep. |
| docs/OPERATIONS.md, "Retention" | The rules by the result's own time instead of the read's; a kept file outlives its working snapshot; what a kept job's payload holds. A new part, "Kept results": how much is kept and until when, planning the size, and what an operator can do before a result's time. |
| docs/SECURITY_REVIEW.md | A section on results that outlive their read: what must hold, how, the code, the tests, what a reviewer looks at, what is not covered. |
| docs/DEPLOYMENT.md | The sentence that pointed at this slice for a removal command says that there is none and where to read on. |
| ADR 0003, 0020, 0025 | Notes where ADR 0026 made a sentence true, or true only for some connections. |

## Decided here

**No command removes kept results before their time, and the documents say so.** docs/S25B2_SCOPE.md had left "a way to remove kept
results" to this slice. It is code, not a document: a deletion across identities needs its own rights, its own audit entry and an answer to
what becomes of an issued document's record. What a deployment has today is stated: a revocation at the product closes every page and
download at once, and the data goes at its time. A deployment that promises to erase one customer's data on request needs the command
first; it stands on docs/ROADMAP.md before the admission to production.

## Not in this slice

Legal holds; a register for the tenant (ADR 0026 decision 9); the backups' own retention, which is the operator's.

## Checked

The query of docs/OPERATIONS.md, "Kept results", was run against the PostgreSQL 16 schema at migration 016. The tests that docs/SECURITY_REVIEW.md names exist by
those names. No behaviour was changed, and the suites are those of S26-C, which this slice is written beside.
