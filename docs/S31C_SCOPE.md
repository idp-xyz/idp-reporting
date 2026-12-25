# S31-C · The datasets page

2026-12-24. The third slice of milestone M2 (docs/ADR_0032_DIRECT_SOURCES.md, docs/ROADMAP.md) and the one that makes it usable: a modeler makes a dataset over a view in
the console, a second one publishes it, a designer makes a report of it, and a reader opens that and sees their own companies, with no code written anywhere. The ADR's
questions 1 to 3 were still the product owner's (answered on 2026-12-25, as recommended); this slice builds on the recommended answers.

## What

| Part | Content |
|---|---|
| The page 数据集 | `console/assets/datasets.js`, for the role `modeler`: the datasets of a directly read product, the definition of one, a preview, its versions, publication, withdrawal, deletion. |
| `direct.Tables` | A second evaluator of a definition, over rows in memory, with the meaning of the PostgreSQL statement. The demo reads it now, S31-E (an API's rows) and S31-F (files) will. |
| `reporting-demo -direct` | A fourth product, `warehouse-direct-demo`: `demonstration` is a few synthetic tables in memory, a path is a connection's `options` for a real database. |
| The acceptance task of M2 | Tasks D1 to D4 (docs/UX_BASELINE_S07.md) in CI's real browser on a real PostgreSQL that `scripts/demo_warehouse.sql` fills and a read-only account reads. |
| What the console says of its deployment | The badge follows the server's `profile` and admission; each connection shows where its data comes from; the administrator sees each binding's companies. |

## Decisions of this slice

1. **The first draft is the page's, every decision is a field.** Names come from the comments of the source, types from its types. A number that names something (`item_no`,
   `customer_id`) starts as a text and a price as a metric that is not added up. The person changes what is wrong; the server judges the result.
2. **Whose a row is is never guessed.** A wrong scope column shows people each other's rows and nothing would say so. The page has no default, says what the choice means,
   and neither previews nor saves without it. The publisher is told to look at it once more.
3. **What is wrong is said where it is wrong,** under the field or the column, all of it at once, in words for each of the server's codes. A code the page does not know is shown
   as it is. Changing anything takes the marks off, because they were about another definition.
4. **No SQL on the page,** neither typed nor shown. A join, a conversion or a filter that is always the same is a view in the database; the page says so.
5. **What is not saved is kept in memory only,** per product and dataset, named in the list, and cleared at sign-out.
6. **The rows in hand answer as the database does.** `Tables` and the PostgreSQL statement are run over the same table and compared, for every operator on every type, the
   groups, the business date and values that do not fit. An hour that a clock change repeats is taken the second time, a time that it skips is read on the clock from before
   the change: PostgreSQL's rule, now written down for both (docs/API.md).
7. **Data is never the console's to translate.** On the English page the cells, headers, titles and names that people gave are marked `translate="no"`.

## Not in this slice

A second database (S31-D), an API (S31-E), files (S31-F). A copy of a dataset to another product. Choosing single operators of a filter: a filterable column takes all that its type
has. Changing connections or bindings in the console (ADR 0021).

## Checked

`console/datasets.dom.test.mjs`: the way from a view to a reader's rows and the withdrawal, the definition that is sent held to one written out by hand, refusals at their place, exact sums and
counts of groups, conflicts of two people, a file's datasets, a source that is away, the page in English. The two evaluators against each other on PostgreSQL. In a real browser: the page
at 1440, 768 and 390 px, light and dark, contrast and overflow, in Chinese and English, and D1 to D4. docs/HISTORY.md says what was found on the way.
