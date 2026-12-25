# ADR 0032 · Two ways in: a system that implements the protocol, and a system the platform reads directly

Date: 2026-12-23. Status: **accepted** by the product owner on 2026-12-25; question 5, a fact, is still to be told. On 2026-12-23 the product owner said the platform is for "任何需要
报表的系统" (ADR 0030 decision 1) and was then asked one question, whether to add direct connection, with this recommendation: both
ways side by side; the protocol for a system that keeps its rights in its own hands; direct connection first to a read-only database,
then to an API and files; datasets defined in the platform, rights kept by the platform, the data class marked on every result. The
owner answered "按你的建议" to that question. Decision 1 and the order of decision 8 are therefore the owner's. **How** the platform
decides who sees which rows, who defines a dataset, and what is stored are contract-level (CODING_STANDARDS.md) and were not in that
question: they are the five questions at the end, and the owner's answers follow them. It is milestone M2 of docs/ROADMAP.md.

Note, 2026-12-24: on that day the product owner delegated the open decisions ("你作为企业报表专家，你来帮我确定，并完成所有的实现"). The work has begun on the
recommended answers to questions 1 to 4; on question 5, a fact only the owner has, it begins with PostgreSQL, whose driver is there. By CODING_STANDARDS.md a
delegation starts the work and is not the answer, so the status stayed `proposed` until the owner answered them on 2026-12-25. S31-A (docs/S31A_SCOPE.md) made
decisions 3, 4, 5, 7 and 9 precise: an account is refused for any right to write outside the system schemas, whether or not it may read there; a database that does not
answer does not stop the start; a dataset without a business date is asked for today only; what has expired is emptied by the servers and removed by the sweep.
S31-C (docs/S31C_SCOPE.md) is the page and the milestone's acceptance task. S31-D (docs/S31D_SCOPE.md) took MySQL for the second database, engineering's choice under the delegation of
2026-12-24: it is what business systems here most often run on after PostgreSQL. What the first real systems run on (Q5) is still the owner's to say, and a third database is one more package. S31-E (docs/S31E_SCOPE.md) made
the API of decision 8 precise: a request takes the place of a relation, what the API narrows is narrowed again by the platform, an answer that may have left rows out is refused, and what a key may do cannot be asked, so that decision 3's refusal of an
account that can write has no counterpart there. S31-B (docs/S31B_SCOPE.md) made decision 6 precise: a product's datasets are the platform's or its file's, never both; a publication asks the source whether the definition
fits; a preview reads with the modeler's own companies; a withdrawal needs no second person and also ends what was already made from the version. S31-F (docs/S31F_SCOPE.md) is the files of
decision 8: ADR 0012's manual datasets as an engine of this adapter, with this ADR's rights, but in the platform's own database and not in a second one, which was a question to the owner in ADR 0012 (answered on 2026-12-25: yes). Their data class is
`manual-entry`, not decision 9's `direct-read`.

## Context

A system connects today by implementing the reporting source protocol: a catalogue, frozen reads, pages, and an authorization asked
again at every disclosure (ADR 0022). Its team writes and runs that service. It is the right contract for a product that has its own
model of rights and engineers who can change it. It shuts out everyone else: a purchased system, a system without a team, one whose
owner needs three reports by next month.

The baseline rules direct access out. "平台不会……直接调用产品的私有数据库适配器" (docs/s00/INTERFACES.md), "不……从平台跨库执行产品 SQL"
(docs/REAL_SOURCE_ONBOARDING.md), "不能暴露任意 SQL" (the adapter contract). The reasons are good: a private table changes without
notice; a service account is not the person who asks; the system, not the platform, knows who may see what. The owner's prototype,
which is the specification of the interface, has the other way in: a 数据中心 where a dataset is defined over a file, an API or a
read-only database, with connections and credentials held by the server as references. ADR 0008 left it out.

The difference between the two ways is one thing: **whom the platform asks whether this person may see these rows.** With the protocol
it asks the system. With a direct connection there is nobody to ask, and the platform must decide from what the operator told it.

## Decision

1. **Both ways, side by side** (the owner). The protocol does not change and stays the way for a system that wants to decide every read
   itself. A connection that the operator declares `"adapter": "direct"` is read by the platform. One system is connected one way; a
   system can move from direct to the protocol later under a new connection.
2. **A direct source is an adapter, not a change of the core.** `adapters/direct` implements the four calls of `reporting.Adapter`. The
   core, the worker, the snapshots, the exports and the designers do not learn that it exists, as ADR 0012 decision 1 said of a manual
   source. The baseline sentence above gets one exception, written into docs/s00/INTERFACES.md: a connection declared direct, under this
   ADR's rules.
3. **The connection is the operator's** (ADR 0016 stands). Address, TLS, the name of the environment variable that holds the credential,
   the schemas that may be read, the time limit and the number of statements at once are in the server's configuration file. No route
   and no page takes a connection string. The database account must be read-only: at start the platform refuses an account that is a
   superuser or can write to a relation it may read. The deployment guide recommends a replica.
4. **A dataset is defined over one relation, and nobody types SQL in the console** (Q3). A relation is a table or a view in an allowed
   schema, or a named query the operator wrote in the configuration file, reviewed as that file is. A definition picks columns, gives each
   its label, type, scale, currency, whether it may be absent (ADR 0028) and whether it is a dimension or a metric, declares filters and
   sorts (ADR 0023), may name the column of the business date, and may group: dimensions as the group, metrics as `sum` or `count`. The
   platform writes the statement: identifiers only from the definition and checked against the database's own catalogue, every value bound
   as a parameter. A join or a formula belongs in a view or in the operator's named query. A value that does not fit its declared type or
   scale fails the read; nothing is rounded.
5. **Rights: the binding says which companies, the definition says which column** (Q1).
   - A definition names its **scope column**: the column that holds the company, warehouse, branch or customer a row belongs to. This is the
     `company_ids` every query already carries, so nothing new travels.
   - A binding gains, for each direct product, the companies the person may read: a list, or `*`. It is in the bindings file, with the
     operator's review and reload, like the roles. A person sees rows whose scope value is in their list. Rows without a scope value, and a
     dataset without a scope column, are for `*` only. A product without an entry is refused.
   - Every person bound to the product sees every published dataset of it. Data for fewer people goes in another connection, as ADR 0012
     decision 5 has it.
   - `AuthorizeCurrent` judges by the bindings in force **now**: still bound, the companies still covered, the dataset version still
     published. A reload that narrows a person stops the next page, download and scheduled run.
6. **Who defines a dataset** (Q2). A sixth role, `modeler`, which no binding has by default. A definition is versioned and lives in the
   tenant's shared space, and a second `modeler` publishes it, as ADR 0018 decision 3 has it for shared designs. Reports pin a version, so
   several versions may be published at once; each is withdrawn on its own.
7. **A read is frozen in the platform's store** (Q4). `PrepareRead` runs one statement in a read-only transaction with a time limit, keeps
   the rows and their totals, and answers pages from what it kept, so that the second page is the first page's data. The kept rows are the
   reader's own (row-level security), live at most 15 minutes as every read does, and are deleted by the sweep. The watermark is the moment
   of the read. A table that is updated in place cannot say what it held last month: the definition's date column narrows by business date,
   and the state of a row is the state when it was read. The page of a dataset says so.
8. **The order: PostgreSQL, one more database, an API, files.** The driver for PostgreSQL is already in the platform. The second database is
   the one the first real systems use (Q5). An API source is a fixed https address from the configuration and one request whose answer is
   rows. Files are ADR 0012's manual datasets, whose decisions 1 to 4 and 6 to 9 stand; its decision 5 is replaced by decisions 5 and 6 here.
9. **Marked as what it is.** The closed set of data classes gains `direct-read`, shown on screen, in the PDF's footer and in the workbook's
   metadata as 直连读取（口径与权限由报表平台配置）. The evidence names the dataset definition's version and the moment of the read.
10. **No official issue from a direct source.** An issue needs a system that confirms the number (ADR 0003), and a direct connection has none.
    Prints without a number are M4's. A system that needs both connects by the protocol.

Not decided here: joins across relations in the console (the prototype's 关系); rules on rows beyond one scope column; bindings changed from
the console (ADR 0021, which many direct connections would make more pressing); a system that **sends** rows and gets documents back, which
is how a warehouse system often prints, and which M4's ADR takes up.

## Alternatives

- **The protocol only, with kits for each language.** It lowers the cost and leaves out every system nobody can change.
- **A gateway product between the two**: a separate service that speaks the protocol on one side and SQL on the other. It keeps the
  platform's rule on paper; the gateway would hold the same definitions and decide the same rights, in a second program to run. Because
  `direct` is an adapter behind the four calls, it can be moved out later if that is ever wanted.
- **SQL typed in the console**, reviewed by a second person. The most flexible, and every definition becomes a program that must be read for
  what it exposes and what it costs the database. The operator's named query gives the flexibility under a review that exists.
- **Copy the tables into the platform.** A data warehouse, which docs/PRODUCT.md says the platform is not.

## Slices

| Slice | What |
|---|---|
| S31-A | `adapters/direct` over PostgreSQL, definitions read from a file beside the configuration; the companies in the bindings; the frozen read; the data class; the security review's section. **The first real data can be read here, before any page exists** |
| S31-B | Definitions in the platform: the store, the role, versions, approval, the routes, the audit |
| S31-C | The console's 数据集 page: choose a relation, columns, filters, scope; a preview; publish |
| S31-D | The second database: MySQL |
| S31-E | An API source |
| S31-F | Files (ADR 0012's S08-B and S08-C under this ADR's rights) |

They need S26-B and S26-C first: real tables have absent values, times and metrics that must not be summed (ADR 0028).

M2 is accepted when this passes in the real browser in CI, with no code written for the system: on a connection the operator configured, a
`modeler` defines a dataset over a view, a second one publishes it, a designer makes a report of it, and a reader sees only their companies.

## Consequences

- **For a direct connection the operator answers for the rights.** If a person changes branch in the system, the platform goes on by its
  bindings until they are changed. The protocol does not have this gap, and the deployment guide says it where a connection is declared.
- The platform holds a credential to a business database. docs/SECURITY_REVIEW.md gains a trust boundary: the credential, the statement
  builder, the load on the system, the definitions.
- A view that changes under a published definition fails its reads (a missing column, another type) and changes nothing silently.
- At most 100 companies in one query and 1000 rows in one read hold here too, until S29 for the rows.
- Milestones no longer wait for Parcel to have real data, only for one read-only account on one real database.

## Questions for the product owner

1. **How does the platform know who may see which rows?** Recommended: one scope column per dataset, and a list of companies per person in
   the bindings file, changed by the operator (decision 5). The other answer is rules edited in the console, which needs ADR 0021 first.
2. **Who may define and publish a dataset?** Recommended: a new role `modeler`, and a second one to publish (decision 6), because a
   definition decides what data is exposed. The other answers: the existing `designer` and `publisher`, or no second person.
3. **No SQL typed in the console?** Recommended: none; tables, views and the operator's reviewed queries only (decision 4).
4. **May the platform keep a direct read's rows for up to 15 minutes**, and the snapshots, exports and scheduled results made from it as long
   as ADR 0026 keeps those of any source? Recommended: yes (decision 7).
5. **Which database do the first real systems run on?** Not a recommendation but a fact only the owner has: PostgreSQL is built first because
   its driver is there; the answer decides S31-D, and if the first system is not on PostgreSQL, S31-D moves before S31-B.

## The owner's answers (2026-12-25)

The owner was shown each question with its recommended answer and agreed to all of them, as recommended.

1. One scope column per dataset, and the companies of each person in the bindings file, changed by the operator. The owner was told what it rests on: a wrong list shows a
   person the wrong rows, so the lists are checked person by person before a deployment goes live.
2. The role `modeler` defines a dataset, and a second person publishes it.
3. No SQL is typed in the console.
4. The platform may keep a direct read's rows for up to 15 minutes, and what is made from it as long as ADR 0026 keeps the results of any source.
5. Not told yet. PostgreSQL and MySQL can be connected today; another database is one more package.
