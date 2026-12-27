# ADR 0038 · A label stays here and goes to PHI with every print

Date: 2026-12-25. Status: **accepted** 2026-12-27. The direction is the product owner's, and the three questions at the end stand as recommended. It changes decisions 1, 2, 6 and 9 of
ADR 0035 and gives up one promise of its decision 2.

## Context

ADR 0035 sent a published label to PHI once, where it was kept as a template that PHI's own page, its integrations and other systems printed by its number. The day it
worked, the product owner looked at the two products together and said on 2026-12-25:

- PHI is a printing interface and nothing else (asked as "我们的Phi只是对外提供打印端口的，对吗").
- "设计好的标签为什么要给phi保存呢，在reporting 中不就可以了吗": why should PHI keep a label that was designed here.
- "不能通过phi的打印接口参数的形式吗，然后在phi中不同的打印类型进行想要的处理，没有了reporting ， 在phi中的打印没什么太大的意义，因为数据是动态的": hand it over with the
  print, and let PHI treat each kind of print as it needs; printing in PHI means little without the system that has the data, because the data changes with every print.
- "仓库系统自己设计的报表也可以通过phi的api提交打印任务": a warehouse system that designs its own reports sends its prints through the same interface.

Two copies of a label also cost something every day: a list of what PHI was still to be told, sent again until it answered; five states a person had to understand
("published" was not "printable"); names that had to be free in two places; and, after a restore of either side, two products that disagreed.

## Decision

1. **A label lives here only.** Publishing says that this version may be printed. PHI is not told, keeps no label and has no list of them. As before, PHI has to draw the
   version before it is published, for every kind of printer it has.
2. **Every print hands PHI the label and its values in one request**: `POST /v1/jobs` with the converted label, its parameter schema, the values, the printer and the number
   of copies. What is sent is what was converted when the version was published, byte for byte, so a later version of this program does not change a label that was approved.
3. **Printing is a page here, and a route.** A person opens a label, fills in its fields, chooses a printer, and sees PHI's picture of exactly these values. A system does the
   same with `POST /labels/{id}/prints` under an identity of its own, or goes to PHI by itself with a design of its own.
4. **This platform keeps no queue.** A print that PHI did not answer is not kept and tried later: labels that come out an hour after somebody walked away are worse than none.
   The person is told, and the same request sent again is printed once, because it carries the same key. PHI owns everything after it has taken the job.
5. **It says what PHI says, and no more.** The page lists the latest prints of a label with PHI's stage in plain words. "已送到打印机" is not "已打印": most printers never say that
   the paper came out. Where PHI does not know, the page says so and asks the person to look, and prints nothing again by itself.
6. **The operator names the sites** a tenant may print at (`phi.tenants[].sites`, decision 9 of ADR 0035). A tenant sees the printers of its sites and no others. A tenant
   without a site designs and prints nothing from here.
7. **A label that is not published can be tried on paper**, one copy at a time, by whoever may design or publish it. A picture does not show whether a code can be scanned.
8. **The states are two**: published and withdrawn. Withdrawing takes effect at once, because there is nobody to tell.

## Alternatives

- **As it was (ADR 0035).** Its one advantage is that labels print while this platform is stopped. The values come from a system that is running then, and a business system that
  must be independent of this platform can send PHI its own design.
- **A queue here, sent again until PHI answers.** It is right for a message that must arrive some day, and wrong for paper that is wanted now.
- **The browser talks to PHI.** PHI's key would be in the browser, and PHI does not know who may print what here.
- **Labels as PDF through the browser's print dialog.** ADR 0035 rejected it: the printer's own codes are sharper and faster.

## Not here

- Values out of a dataset (a label for each row of a result). A report prints labels as one PDF today (ADR 0034); label printers would take the same rows through this ADR's
  route. It is the next thing to build and needs its own slice.
- The PDF of an issued document to a printer through PHI (ADR 0035 decision 8). Nothing here stands against it.
- Cancelling and reprinting: PHI's page does that.

## Consequences

- **While this platform is stopped, none of its labels is printed.** ADR 0035 had promised the opposite and its acceptance asked for it; both are withdrawn. How available labels
  are is now how available this platform is, and docs/OPERATIONS.md says so.
- The values of a print pass through this platform. They are held to the declared fields, sent to PHI and forgotten: not stored, not logged, not in the audit.
- The sender, its states, its metric and its alert are gone. What PHI still has from before is PHI's to clean; nothing here refers to it.
- PHI's key now also prints. Whoever has it can print at every site PHI lets it into.
- The acceptance of labels stays open: a label printed on a ZPL and on a TSPL printer, and every code read back.

## Questions to the product owner

The work went by the recommended answers. On 2026-12-27 the owner confirmed all three as recommended.

1. **Who may print a published label?** Recommended: everybody of the tenant who may sign in. Whoever stands at the packing table is not a designer, and the label was published to be
   printed. Every print is in the audit with who and when. The other choice is a role of its own, "may print", which the operator would have to give to people one by one.
2. **What is kept of a print here?** Recommended: who printed which label when, and PHI's number of the job; not the values. PHI keeps the values with its job for as long as the
   deployment there says, so a question about a certain carton is answered there. The other choice is to keep the values here as well, with a lifetime.
3. **May a label be unprintable while this platform is stopped?** Recommended: yes, as the consequence of what the owner said above. If a site cannot live with that, its own system
   keeps the design and sends it to PHI itself.
