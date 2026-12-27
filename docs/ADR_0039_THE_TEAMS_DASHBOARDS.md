# ADR 0039 · The team's dashboards, and deleting a dashboard

Date: 2026-12-26. Status: **accepted**. Who may see a dashboard is the product owner's (CODING_STANDARDS.md). It was the question of ADR 0037, and the owner answered it on 2026-12-26 with its recommended answer, and asked for the deletion with it: "看板共享按你的建议，删除功能也加上".

## Context

A dashboard was its maker's alone. To show the same figures to a colleague one made a report of it, or the colleague made the dashboard again. And a dashboard could not be deleted: a person had sixteen, of twenty versions each, and one that was not wanted any more stood in the list for good.

Reports and document templates already have a shared space of the tenant (ADR 0018, ADR 0031): a colleague publishes what one has saved, and whoever may read its data reads it.

## Decision

1. **A tenant has shared dashboards**, `/team/dashboards`, beside everybody's own. They are the same documents in the same store, under the reserved owner of the shared space. A dashboard holds no row: every one who opens it reads the data as themselves, and sees what they may.
2. **A second person publishes.** Whoever saved a version cannot publish it (409 `APPROVAL_REQUIRED`). A later version waits in the same way, and until it is published everybody goes on reading the one before.
3. **Whoever may read its data sees it, and there is no list of names.** The caller is bound to the product, and the product's catalogue, as it answers this caller at this moment, holds the dataset version with every column the dashboard shows. Otherwise it is not in the list, and opening it is refused.
4. **What is not published is not a reader's.** Versions and the history of a shared dashboard are for designers and publishers. A `viewer` has `GET /team/dashboards`, with what is published, and `GET /team/dashboards/{id}/published`.
5. **Sharing makes a copy.** 共享给团队 puts one's latest version into the shared space as a new dashboard. One's own stays as it is, and later changes are made to the team's. Two that followed each other would let somebody change, from their own page, what others read.
6. **A dashboard can be deleted, with all its versions, and that cannot be undone.** One's own at once. The team's while it is not published: one that is published is 409, as a report is, so that what people are reading is first withdrawn, which is a publisher's. The console does both after one question where the person may do both, and otherwise says whom to ask. Saving, sharing and deleting are a `designer`'s, and are in the audit.
7. **A space holds 64 dashboards**, not 16: a tenant shares one space. A dashboard keeps its twenty versions; the console says at the twentieth how to go on.
8. **One whose dataset has gone on to another version is on the list and says so** (`available: false`). It does not open and can be deleted. It used to vanish from the list and still count. One's own always is there; the team's only for those who work on it, and only while the product still has some version of that dataset for them, so that the list tells nobody of a dataset they do not have.
9. **An empty document is no document.** A store that is left with nothing writes the empty document (PostgreSQL, where the application has no right to delete the row) or removes the file. Reading an owner without a document has always given the same answer, so there is no migration.

## Alternatives

- **A list of people, or a link.** A list has to be kept by somebody and is wrong the day a person changes departments. A link says nothing about the right to the data. The product already knows who may read what.
- **Everybody in the team publishes their own.** It is one step less, and a figure that a team works by has then been looked at by one person only.
- **Show a dashboard with the widgets a person may see.** They would not know that something is missing.
- **Delete a published dashboard at once.** Others are reading it, and their page would be gone without a word.

## Consequences

- 看板 is in the navigation of everybody, also of who may only read.
- A server of the version before refuses a store with more than sixteen dashboards in one space. After a rollback the dashboards of such a space do not open until the newer binary is back. Nothing of them is lost.
- `GET /embed/dashboard?dashboard=<id>` also opens a dashboard of the team's, as it is published, and to be read only.
- The column layouts of 自助查询 stay a person's own.
