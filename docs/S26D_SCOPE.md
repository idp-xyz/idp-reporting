# S26-D · The documents of the values

2026-12-24. The last slice of ADR 0028 (docs/ADR_0028_CATALOGUE_SEMANTICS.md). S26-A to S26-C made absent values, instants and declared sums; the API and the
protocol were documented with them. This slice writes what is left: what a product must declare, what a reviewer must look at, and notes in the
older decisions that ADR 0028 changed. No code, no migration, no change of the API or the protocol.

## What

| Document | Change |
|---|---|
| docs/REAL_SOURCE_ONBOARDING.md | "字段的三项声明": `nullable`, `datetime` and `aggregation`, when to use each, what happens without it, what the product explains; the usual mistakes (placeholder values, `ne` and absent values, the day's boundary, a `sum` that is none); the order of the upgrade. |
| docs/SECURITY_REVIEW.md | A section on absent values, instants and sums. |
| ADR 0003 | A note on decision 2: a group's key may be `null`. |
| ADR 0004 | Notes on decisions 2, 5, 6 and 8: absent keys, cells and sums, only declared sums, `NOT_SUMMED`. |
| ADR 0023 | A note on decision 1: `null`, `not_null`, `datetime`, the place of absent values in a sort. |
| ADR 0024 | Notes on decisions 1 and 3: subtotals of declared sums only; date-time and empty cells in a workbook. |

## Not in this slice

A product's own catalogue. The declarations are each product's to make (docs/ROADMAP.md, MR and the admission to production).

## Checked

The rules and tests named exist by those names. The suites are those of S26-C, which this slice is written beside.
