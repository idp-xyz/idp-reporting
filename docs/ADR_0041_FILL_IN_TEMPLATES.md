# ADR 0041 · Templates that people fill in

Date: 2026-12-27. Status: **accepted**. What the platform keeps of what people type, who sees it, and whether such a document has a number are the product owner's (CODING_STANDARDS.md). The owner asked for it on 2026-12-27 ("如何可以自由设计模板，即使没有数据源，也可以基于模板直接输入信息然后输出报表") and answered the three questions at the end the same day, each with its recommended answer.

## Context

A document template names a dataset. Without a product to read from, a person could not design one for themselves, and nobody could make a document of what they know: a delivery note, a receipt, a certificate that no system holds. Labels already work the other way round (ADR 0035, ADR 0038): a label declares its fields, and a person types the values.

## Decision

1. **A template may declare its own fields in the place of a dataset.** It is a 2.x template whose binding is `{"integration_id": "~fill", "dataset": {"id": "fill", "version": "1"}}` and which has `fields`. A field is a text, a whole number, a decimal number, a date or a choice from a list; it is filled in once in a document or on every line of its table; it may be required, and a number on the lines may be added up. A decimal number may be the product of two other numbers, and is then worked out and not typed. No deployment can name a product `~fill`, and no snapshot is of it, so that nothing that needs a product takes such a template: not a query, not a report, not an issue.
2. **It is designed, saved, versioned, shared and published as every other template**, with the same roles: a `designer` saves, a `publisher` publishes, and in the team's space the second person publishes (ADR 0018).
3. **Everybody who may sign in to the company fills in what is published**: their own templates and the team's, on the page 填写单据. A `viewer` is enough.
4. **What was typed is laid out by the code that lays out everything else.** The server checks it against the fields of the published version, works out the products and the sums with exact decimals, and makes a snapshot of the template's own columns of it. Pages, wrapping and refusals are those of every document. The console shows what is wrong as it is typed; the server decides.
5. **A record is the person's who typed it, and nobody else's.** It is saved when they save it, print or download, can be opened, changed, put out again and deleted, and stays until they delete it. No role opens another person's record, not even an `administrator`. A person keeps at most 500 records, a record holds at most 256 KiB and 100 documents, a document at most 500 lines.
6. **The document is not an official one.** It has no number. Every page says at its foot "人工填写，未经系统核对 / Entered by hand, not verified", in a place no template can cover or remove. A template of this kind cannot show a number of issue, and saving one that does is refused.
7. **The file is not kept.** It is made of the saved record each time, with the version of the template that is published. When the template has another version by then, the console takes what was typed over to it, says which fields are gone, and asks to look at it again. When the template was withdrawn, the record can still be read and deleted.
8. **The audit says that a document was made** (`fill.output`), of which record and by whom. It does not say what was in it, and neither do the logs nor a refusal: a refusal names the field and the line, never the value.
9. **An erasure takes the records along** (S33-A): `reporting-migrate erase` of a person or of a tenant deletes them. An erasure of one product does not: no product has a part in them.
10. **The pictures of such a template belong to the space it is in.** Sharing one with the company copies its pictures and its background into the company's shared store, and everybody who can sign in to the company sees them on the document. A template of a dataset keeps its pictures with its maker, as before.
11. **Later it can be connected to data.** The fields are mapped to a dataset's columns, and the result is a new template of the person's own, with the same layout. The one that is filled in stays.

## The questions, answered by the owner on 2026-12-27

1. **Is what people type kept, and for how long?** Recommended and accepted: it is kept, only the person who typed it sees it, and they can change it, put it out again or delete it; it stays until they delete it.
2. **Who may design and who may fill in?** Recommended and accepted: designing and publishing keep the rights they have; once published, everybody who can sign in to the company may fill it in.
3. **Does such a document get an official number?** Recommended and accepted: not in the first version, and the foot of the page says that it was entered by hand.

## Alternatives

- **A table people paste (ADR 0012) and a template of it.** It exists, and it is for figures that others read: a second person confirms them before anybody sees them. A delivery note for one customer does not want that.
- **Keep nothing.** Then a mistake means typing everything again, and people would keep the values in a file of their own.
- **An official number.** The number says that the platform vouches that the document is what the source confirmed (ADR 0003). Nobody confirms what one person typed.
- **Formulas.** One product of two numbers and the sum of a column make the documents that were asked for. More is a language to learn and to get wrong, and a spreadsheet already does it: its rows can be pasted.
- **Fields filled in on a template of a dataset.** A document that is partly the source's and partly somebody's would need to say which is which.

## Consequences

- A migration (029) adds the table `fills`. After it, run `reporting-migrate roles`, with `--sweep-role` when there is one.
- A server of the version before cannot read a space that has such a template: after a rollback the templates of that person (or of the team) do not open until the newer binary is back. Nothing of them is lost.
- The embed page does not show these templates: it has no page to fill them in, and a product that embeds has its data.
- The company's shared store holds at most 64 pictures and 32 backgrounds for these templates, and there is no page yet to delete one.
- `POST /fills` is not idempotent. When its answer is lost and the person saves again, there can be two records.
