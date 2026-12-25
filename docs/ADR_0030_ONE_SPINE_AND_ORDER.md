# ADR 0030 · One spine and one order: a reporting platform for any system, the report in the middle, the core first

Date: 2026-12-23. Status: **accepted** for decisions 1 to 6. On 2026-12-23 the product owner said the original design and
planning had become scattered and its goal unclear, was given the review below with four recommendations, and answered
"按你的建议". Asked then what the review could not read in the repository, the owner gave the three answers of decision 1.
None of the six decisions is contract-level (CODING_STANDARDS.md): they say what the platform is for and in what order the
work goes, and every contract-level consequence is left to an ADR of its own, which stays proposed until the owner has
answered its questions. The owner answered the three questions at the end on 2026-12-25. It amends ADR 0027 decision 4 (the order). ADR 0027
decisions 1, 2 and 5 stand.

## Context

Main has not moved since 2026-11-17 (S26-A, pull request #124). Reviewing the repository on 2026-12-23 found that each part is
sound and that nothing ranks the parts.

**The goal was restated four times and never brought to one.** S00 (2026-10-26): a reporting and document platform several
products share, Brant's receivables first. ADR 0003 to 0005: documents issued under the source's authority. ADR 0017
(2026-11-09): what enterprises expect, read as roles, approval, audit, single sign-on, schedules, tracing, two languages.
ADR 0027 (2026-11-11): asked to choose among three directions, the owner answered that all of it is needed. Each statement is
right. No document says who the platform is for or which of its parts comes first, and "both" without an order gives every
slice the same claim.

**The perimeter was built before the core.** Roles, the audit, sign-in, schedules with two deliverers, tracing, object
storage, three designers and 37 samples are merged. What ADR 0027 itself listed as the design problems of a reporting system
is not started: a read is at most 1000 rows, the platform computes nothing, and there is no report a person opens by name.
Their slices (S28 to S30) were placed last, behind S27.

**S27 waits for others, and everything waited with it.** ADR 0027 decision 4 put the first real source before S28 to S30.
S27 waits for the owner's answers to ADR 0029 (pull request #118, open since 2026-11-12), for Parcel's own ADR to be read,
for how identities map, and for an environment Parcel does not have. Decision 4 said that S28 goes first in that case. It did
not happen: nothing was started in five weeks.

**The platform was designed for two products, and the owner means any system.** Every decision since S00 assumes a source
product whose team implements the platform's contract and decides every read (ADR 0022: four operations, frozen reads, a
checker). The owner's prototype, the specification of the interface (ADR 0008), has a data centre in which a designer
defines datasets over a file, a business API or a read-only database; ADR 0008 left its data model out. Its 37 templates are
24 of a warehouse, 7 of transport, 4 of trade and 2 general: pick lists, labels, bills of lading, statements. The prototype
has no dashboard and no schedule. Neither of the two products named so far is a warehouse system.

**Status is in too many places.** 28 ADRs, 77 scope documents, a progress line in ADR 0017 that names 21 slices in one
sentence, a README whose "现状" is dated 2026-11-06. Three branches of unfinished work exist on one machine only
(docs/ROADMAP.md), one of them holding an amendment of ADR 0020 with the owner's answer that never reached main.

## Decision

1. **What the platform is for** (the owner, 2026-12-23, in the owner's words).
   - Which systems connect: "任何需要报表的系统". The platform is a general reporting platform. Brant and Parcel are two of
     the systems that connect and are not its boundary.
   - Which of the scenarios matter, the floor printing hundreds of pick lists and labels or finance reading statements and
     detail: "这些场景全都有".
   - A deployment that several customers share, or one per customer: "都支持". This is the S00 baseline, one implementation
     for both.
2. **One spine: a connected system → dataset → report → outputs.** The report (S28) is the object in the middle. A layout is
   a report's table. A document template is a report's page: bands, a pre-printed form, barcodes, the whole result as one
   document or one per group (ADR 0004). A dashboard is charts of reports on a page, an export is a report's file, a
   schedule is a report's calendar, and an official issue is one row or one group of a report under the source's authority
   (ADR 0003). Nothing built is dropped and "both" stands (ADR 0027 decision 1): the document system is an output of the
   reporting system and stops being a product beside it. What a report holds and who may see it is S28's own ADR.
3. **docs/PRODUCT.md is the product definition.** One page: who the platform is for; the six scenarios in the order they are
   built; what the platform does not do; what "enterprise" means, as what is already there and what is measured. It changes
   only by an ADR. A slice that serves none of its scenarios needs a reason in its scope document.
4. **The order.** This amends ADR 0027 decision 4.

   | | What a person can do | Why here |
   |---|---|---|
   | M0 | Nothing visible: S25-C and D, S26-B to D | The protocol stops moving before another system implements it; S30 needs S26-C |
   | M1 | Open a report by name, give its parameters, run it, print or export it (S28) | It depends least on the contract, and without it nothing that follows has anything to open |
   | M2 | Connect a system without its team implementing the whole protocol | "Any system" (decision 1); today only a system that implements the protocol gets in. Also the shortest way to real data |
   | M3 | Results beyond a thousand rows (S29) | Detail reports, and the lines of a wave of pick lists |
   | M4 | Print a batch of documents or labels; issue a batch (S24-B and C, and what a print without a number needs) | "All of the scenarios" (decision 1); after M3 |
   | M5 | Grouping, pivoting, charts of a summary (S30) | Last, because a dataset can often be grouped where it is defined |
   | MR | Parcel, one thin dataset, reconciled (S27) | Beside the others; it starts when what it waits for ends and no longer gates them |

   ADR 0027's rule is kept: Parcel implements the protocol's latest revision, once. What decision 4 protected is kept
   another way: S29 changes the protocol's bounds without a real implementation behind it, so its ADR is written against
   what is known of Parcel (the discovery, Parcel's draft ADR, ADR 0029's second decision). The ADRs of M1 and M2 are written
   at the same time, because the owner's answers are the longest wait of each.
5. **The perimeter is frozen until M5.** docs/ROADMAP.md lists what is parked and where each piece stands. Parked is not
   rejected: the branches and documents are kept. Defects, security, dependency updates and whatever a milestone itself needs
   are not frozen.
6. **docs/ROADMAP.md is the one place that says where the work stands.** A milestone is something a person can do from
   beginning to end, and it is accepted when that task passes in the real browser in CI, as the baseline tasks of
   docs/UX_BASELINE_S07.md are. The pull request that lands a slice updates the roadmap. The progress lines of ADR 0017 and
   ADR 0027 are not updated any more. Scope documents and docs/HISTORY.md go on as they are.

What does not change: exact values; fail closed; a core that needs only the standard library; the five checks; the rule
that a contract-level decision waits for the owner's answers; and, for a system connected by the protocol, its authority
over every read and every disclosure.

## Consequences

- **M2 puts the platform's founding rule in question, and this ADR does not answer it.** "The source's authority over every
  read" needs a source that can be asked. A system that connects without implementing the protocol cannot be asked, so the
  platform would decide who sees which rows, and it would read another system's database or API itself, which
  docs/REAL_SOURCE_ONBOARDING.md rules out today. That is the adapter contract, what the platform stores, and who may see
  what: three contract-level matters. ADR 0032 states the two ways in side by side. Asked the same day, the owner agreed to add
  the direct one; how it decides rights and what it stores stay proposed there until the owner has answered its questions. ADR 0012's manual datasets are a small piece of the same question and are decided
  with it.
- M4 needs a kind of output the platform does not have: a document that is neither marked as a preview nor issued under a
  number the source confirms. Who may print it and what it says of itself is M4's ADR. S24-B and C (ADR 0025, accepted) are
  part of M4 and are no longer parked.
- S28 reopens the report object that ADR 0024 rejected, as ADR 0027 already said. ADR 0024's reason stands for an export.
- S29 may have to change once Parcel implements the protocol. That cost is accepted in exchange for not waiting.
- One thing the owner accepted in November is parked (question 3): S16-C and D (ADR 0020's amendments). Its unfinished
  branch and S24-B's exist on one machine only and should be pushed before anything else.
- The README's "现状" points to the two new documents and is no longer where status is kept.
- This ADR was proposed and accepted on one day by one conversation. That is within the rule for decisions that are not
  contract-level, and it is the pattern ADR 0027 named as a problem. The answer is the same as there: every milestone from
  M1 to M5 has its own ADR with its questions, and none is built before the owner has answered them.

## Questions for the product owner

1. **How large may one result be?** Recommended: 1,000,000 rows, browsable by page and exportable whole, as S29's design
   target. It is a target without a measurement behind it; S29's ADR sets the protocol's and the store's bounds from it, and
   docs/CAPACITY.md records what is measured.
2. **How fast must a summary be?** Recommended: grouping a result of 1,000,000 rows answers within 5 seconds at p95 on the
   hardware of docs/CAPACITY.md, as S30's design target.
3. **May S16-C and D wait until M5?** Recommended: yes. Schedules work today without them (S16-A and B); S16-D is taken up
   again with the schedule of a report in S28's ADR.

Note, 2026-12-25, before the answers below. The owner had not answered these three. On 2026-12-24 the owner delegated the open decisions ("你作为企业报表专家，你来帮我确定，并完成所有的实现"), and M1 to M5 were
built on the recommended answers, against the sentence above that none is built before the owner has answered. By CODING_STANDARDS.md that delegation starts the work and is not the answer, so the questions stayed open. What was built says of them:

1. A result of 1,000,000 rows is frozen, paged, exported whole and summarised (ADR 0033, docs/CAPACITY.md "Large results"); a database the platform reads itself gives at most 100,000.
2. A summary of 1,000,000 rows takes under 1 second at p95, four at once 1.5 seconds (ADR 0036, docs/CAPACITY.md).
3. S16-C and S16-D waited. A schedule belongs to a report since S28-E, and each reader schedules a shared report for themselves, which is most of what S16-D was for.

## The owner's answers (2026-12-25)

The owner was shown each question with its recommended answer and agreed to all of them, as recommended.

1. One result may be 1,000,000 rows. The owner was told that a database the platform reads itself gives at most 100,000 today.
2. A summary of 1,000,000 rows answers within 5 seconds at p95.
3. S16-C and S16-D may wait until after M5.
