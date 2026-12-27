# ADR 0037 · The console starts from what a person came to do

Date: 2026-12-25. Status: **accepted** as an engineering decision, except the question at the end, which is the product owner's. The owner asked for it on 2026-12-25: walk every page by the business that is done on it, judge it as somebody who uses it ("我觉得现在的ui太难用，没有站在用户的角度设计，自行确认和修改，直到全部走完").

It changes the console and what the console needs to be told. It does not change who may see what, what is stored of the business's data, the source protocol, or how an official number comes about.

## Context

Every page was walked in a real browser, in Chinese and in English, at 1440, 768 and 390 pixels, light and dark, as each of the people of docs/PRODUCT.md. What was found is of six kinds.

1. **The system's own steps were the person's work.** To issue a document, open a template or look at a dashboard one first had to choose a data source, a dataset and a company, freeze a snapshot, and then come back. The page knew which dataset it needed all along.
2. **The words were ours.** 冻结快照, 可信上下文, 数据集绑定, a job's id and a digest as the first thing in a row; a refusal with a code in it.
3. **Things had no place or no name.** Dashboards had no list and no name: one opened a studio and picked an id from a selector. A template that was being edited had no way back to it.
4. **An act that cannot be undone was one click from an act that can.** The documents to issue were ticked beforehand. Opening a second template threw away the edits of the first without a word.
5. **Numbers were not written as people read them.** 9007199254740993.01 without groups, on the screens where they matter most.
6. **The same thing was on several pages**, or a page had every tool at once whether it could be used or not.

## Decision

1. **The navigation is by what a person does, with names.** Using: reports, 自助查询, dashboards, issuing, schedules, tasks and downloads. Making: document templates, labels, datasets. At the foot: the record of actions, connections and rights, the system, the manual. What is open in a studio is an entry of its own while it is open. A person whose roles do not allow a page does not see it. On a wide window the rail is a list of names; beside a studio it is narrow; on a phone it is a drawer. (Note, 2026-12-26, ADR 0038: labels are printed on their page by whoever stands at the printer, so 标签 is among "using".)
2. **The console gets the data a choice needs.** A template, a dashboard and a document to issue each name their dataset. Whoever opens one is not asked to choose it again: the console takes the companies last used with that product, or the first one the person has, and fetches. Where the product does not list its companies the person is asked for one, and what was begun goes on after it. **For issuing the company is never assumed**: where there is more than one, the person says which, because an official number is given for it.
3. **Dashboards are a list, and have names.** A dashboard opens on what it shows, with its latest data; designing it is one button away. The name (1 to 64 characters) is in the dashboard's document, and the list says it with the published version.
4. **Issuing is two steps and a register.** Choose the document; tick which of them; confirm. One and five hundred are the same act (ADR 0025), so there is one way and not two. Nothing is ticked beforehand unless there is only one, because a number cannot be taken back. While documents are being issued, neither the document nor the data can be changed.
5. **Unsaved work is never lost without being named.** Before other data or another design takes its place, the console says what has not been saved, and staying is the first answer.
6. **A thing is shown by its name.** A code, an id and a digest are in the title or under 核对信息, where support asks for them. A refusal says what happened and what to do. An internal name (a snapshot, a binding) is not used where a person has a word for it.
7. **Numbers are in groups of three wherever a person reads them**, tables, totals and charts; the exact text stays in the title and in every file. A date and a time are in the person's own zone and in the order they write it.
8. **What cannot be used now is not shown**, or says in one sentence why not and what to do. Tools of a result come with the result.
9. **Good news passes, bad news stays.** A success is a line over the page for six seconds that moves nothing. A failure stays until it is dealt with.
10. **A PDF that is looked at opens in a tab**, and one that is taken is downloaded.
11. **The server says a little more**, all of it the caller's own already: when a job was admitted (`submitted_at`), the query a job reads (`query`), the name and the published version of a dashboard in the list, and in the audit the id of what was saved.

## Alternatives

- **A new console beside the old one.** Two of everything to keep right, and the old one would never go. The pages stay what they are; their order, their words and their steps change.
- **A wizard over the old pages.** It hides the steps that nobody needs instead of taking them away.
- **Guess the company for issuing too.** It saves one click and may give a customer's number to the wrong legal entity.
- **Keep dashboards nameless and call them by what they show.** Two dashboards of one dataset cannot be told apart.

## Consequences

- The numbers of docs/UX_BASELINE_S07.md move: the team's tasks from 36 clicks to 32 and from one dead end to none; the batch from 9 to 8; the core tasks from 57 to 56, with one page switch more (15), which is the list of dashboards.
- **A dashboard that was saved with a name cannot be read by an older server**, which refuses a document with a field it does not know. A rollback after dashboards were named needs those dashboards saved again without the name by the newer one first, or left alone.
- The manual's figures were taken again, and its words follow.
- The embed page keeps its own frame. It has what changed inside the pages it shows, and none of the navigation.

## Question for the product owner

1. **May a dashboard be shared, as a report is?** Today a dashboard is seen by the one who made it alone, and the page says so. Who may see what is the owner's. Recommended: yes, in the way of ADR 0031: published to the team by a second person, and seen by whoever may read its data, with no list of names. Until it is answered, a dashboard for others is made as a report with charts in its summaries (ADR 0036).
