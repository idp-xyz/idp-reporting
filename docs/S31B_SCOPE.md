# S31-B · Datasets made in the platform

2026-12-24. The second slice of milestone M2 (docs/ADR_0032_DIRECT_SOURCES.md decision 6, docs/ROADMAP.md). A directly read product no longer needs a file that
only the operator can change: the people whose bindings name them `modeler` make its datasets over the API, another of them publishes, and readers have them at the
next request. The page for it is S31-C. The ADR's question 2 was still the product owner's (answered on 2026-12-25, as recommended); this slice builds on the recommended answer.

## What

| Part | Content |
|---|---|
| Role `modeler` | The sixth role. No binding has it by default, and it implies no other: a modeler who reads reports is a `viewer` too. |
| `direct.DatasetStore` | Versions, publications and withdrawals of the datasets of one product in the tenant's shared space; one contract, for memory and PostgreSQL. |
| Migration 019 | `datasets`, `dataset_versions`, `dataset_releases` under row-level security, and the audit's kind `dataset`. |
| `/data-sources` | The products that are read directly; what each can be read from; checks, previews, versions, publications, withdrawals, deletion (docs/API.md "Datasets of directly read products"). |
| The catalogue | An entry of a directly read product has the dataset's `name` and `description`. |

## Decisions of this slice

1. **A product's datasets are in one place.** A connection with `datasets_file` has the file's and takes no other; without it, the platform's. Two places would be two
   answers to "who approved this".
2. **A save is held to its own rules, a publication to the source.** A definition can be kept while the view it needs is still being made. Publishing it asks the
   database, now, whether the relation, the columns and the types are there; a database that does not answer is no publication.
3. **All the problems at once**, each a field, a column's id and a code, at a check, a save and a publication. A code is never a value of the data.
4. **A preview reads as a reader does**: with the companies the bindings give the modeler, never more. Being allowed to describe the data is not being allowed to see
   it. It shows at most 50 rows, in the order the database gives them, without totals, and keeps nothing. A value that does not fit is shown as a problem of the
   definition, without the value.
5. **Several versions may be published at once, each withdrawn on its own**, because a report names the version it was made on. Publishing a second version changes no
   report. A withdrawal says "this version is wrong": from the next request nothing of it is run or opened any more, results already made included. It needs no second
   person, because it only ever shows less, and publishing the same version again brings it all back.
6. **An id is given once.** A deleted dataset's id is not free again: kept results name it. Only a dataset of which nothing is published can be deleted.
7. **Names stay with the modelers.** Tables, columns and comments of the business database are answered to modelers alone. A reader's catalogue has the dataset's own
   words and no name of the source.
8. **The bounds**: 200 datasets of a product, 50 versions of each, 100 versions published at once, 200 publications and withdrawals of one dataset.

## Not in this slice

The page (S31-C). A copy of a file's datasets into the platform: they are saved again by hand or by a script over the API. Bindings changed from the console (ADR 0021).

## Checked

The store: one contract for memory and PostgreSQL, the bounds, eight callers at once, changed rows found, everything again as the application role under row-level
security; the migration up and down. The routes: a dataset from nothing to a reader's result and its withdrawal, every route refused to every other role and for every
other kind of product, a source that is away. The server: the shipped command on a real PostgreSQL source with two modelers and a reader, a view that changes under a
published version, and nothing of the source in the log. docs/HISTORY.md says which runs.
