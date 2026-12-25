# S31-E · An API the platform asks itself

2026-12-24. The fifth slice of milestone M2 (docs/ADR_0032_DIRECT_SOURCES.md decision 8, docs/ROADMAP.md). A business system that has an HTTP API and no database account to give, a purchased
cloud service above all, is read as a database is: the operator writes down one request for each kind of row, and from there on it is a relation like a view. The same definitions, page, rights,
frozen read and refusals. Nobody writes code.

## What

| Part | Content |
|---|---|
| `adapters/direct/request.go` | What the operator configures: the address, the key, and requests: path, fixed body, where the rows are, the columns, and the parameters for the business date and the companies. |
| `adapters/direct/api` | The backend: it sends the request, holds the answer to what was declared, and answers the query over the rows. |
| `adapters/direct/raw.go` | What the text of a value says, exactly or not at all; S31-F will read files by it. |
| `check-connections` | Sends every request once and says how many rows came back as declared, or the code of what is wrong. |
| The datasets page | A request among the relations, marked 接口, with the business date it is asked for already chosen. |

No new dependency, no migration and no new route. `SourceRelation` has the kind `request` and, for one that is asked for a day, `as_of`.

## Decisions of this slice

1. **What the API narrows, the platform narrows again.** The date and the companies are sent so that less comes back, and are not relied on: the rows go through the evaluator that the demo's tables
   go through (`direct.Tables`, S31-C), which is held to the databases' meaning by one suite. An API that ignores a parameter shows nobody a row too many. The suite runs on an API that obeys and on one
   that answers everything to everybody.
2. **An answer that may have left rows out is refused.** A total over the first page looks like a total. Every request must say how it is known that an answer is whole: a count in the answer, a mark in it that there
   is more, or the operator's own word (`always`). Pages are not followed: rows that change between two pages are counted twice or not at all, and the 1000 rows of a read mostly fit one answer.
3. **A request that is asked for a day answers only for that date.** A dataset over it must have its business date in the same column (`REQUEST_TAKES_ANOTHER_DATE`), because for any other date the API would
   leave out rows that nobody would miss. For a time without a zone a day more is asked for on each side.
4. **The key goes to the configured address and nowhere else.** https with the name verified, no redirect followed, no proxy of the environment used, the key in one header that the operator names. Its value and the address are in no
   error, log line or answer.
5. **Nobody can ask an API what a key may do.** The platform refuses a database account that can write; here it can only promise to send the configured requests and no other. The start and `check-connections` say so instead of
   saying that the connection only reads. Choosing a key that only reads is the operator's.
6. **Values are taken exactly or not at all.** Numbers are never a float on their way (`9007199254740993.01` stays), a number with separators or a date in another order fails the read, and so does an answer that is not UTF-8.
   Another company's row is skipped before its values are looked at.
7. **Every request is decoded strictly by itself.** A misspelt `as_of` or `companies` would otherwise be no parameter at all, and a misspelt `whole` no check.

## Not in this slice

Pages of an answer that are followed (S29 decides what a large result is), OAuth client credentials and signed requests, XML and CSV answers, an API that needs one request per company or per day. A system that sends rows by itself (M4's ADR).
Files (S31-F).

## Checked

The common suite on both kinds of API. What is sent, written out by hand: the date, the instants and the wall times, one and several companies, everything, in the address and in a body. Some forty answers that are not
what was declared, each with its code and without anything of the answer. The business date over a day of 25 hours, with an API that obeys and one that does not. The key: four ways to send it, five redirects, an unknown certificate. Time, number at once,
a reader who leaves, an answer without an end. Some sixty options that are refused, by the field and never a value. The shipped server and `check-connections` on an API, without a database. The page in jsdom.
