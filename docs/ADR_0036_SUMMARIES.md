# ADR 0036 · Summaries: the platform adds up the rows it holds, in the groups a person asks for

Date: 2026-12-25. Status: **accepted** by the product owner on 2026-12-25. It is milestone M5 of docs/ROADMAP.md (S30 of ADR 0027). On 2026-12-24 the product owner delegated the open decisions ("你作为企业报表专家，你来帮我确定，并完成所有的实现"). By CODING_STANDARDS.md that starts the
work and is not the answer to what is the owner's own; the two questions are at the end, and the work went by the recommended answers until the owner gave theirs.

## Context

"The platform computes nothing" has been the rule since S00. A report therefore shows rows, a chart draws the rows of one page, and every other cut (by month, by customer and month) is a dataset that somebody has to publish first. It is the largest gap that
is left between this platform and what people mean by a report.

What was missing is there now. A metric says whether it may be added (ADR 0028). A result holds up to a million rows, in parts, each with its digest (ADR 0033). And the platform already adds in three places, by one rule: the subtotals of a table, the
sums of a document's group and its page carries.

## Decision

1. **A summary is the rows of one frozen result in groups, with exact sums.** The groups are by one to three dimensions and, for a cross-tab, by one more across. Each group has the sum of the metrics whose source declares that they may be added, and how many rows it is of. There
   is nothing else: no average, no ratio, no smallest or largest, no count of distinct things, no formula. A metric that may not be added is refused in a summary; what there is of it is the source's own total for the whole read, as today.
2. **A date may be grouped by its period**: day, ISO week, month, quarter or year; an instant by the period it falls in where the dataset is (its `timezone`). The keys are written `2026-12-25`, `2026-W52`, `2026-12`, `2026-Q4`, `2026`.
3. **The groups add up to the source's total, or there is no summary.** The platform compares the sum over all groups with the total the source gave for the read. A difference is an integrity failure: one of the two is wrong, and the platform cannot say which.
4. **An absent value stays absent** (ADR 0028). The rows without a value in a field are a group of their own. A sum of no values is no value and not a zero.
5. **It is made when it is asked for, from the whole result, and is not kept.** A summary is of a frozen snapshot, large or small, and never of a preview, whose rows are only the first ones. Several summaries of one snapshot are made in one pass. A summary is shown only while the
   snapshot may be: the source is asked before, as for a page of rows, and for a large result once more after. No new kind of data is stored; a file that has a summary is a file like any other.
6. **The bounds.** Eight presentations in a report and twelve summaries in one request; eight metrics in one; 100,000 groups held for one request; 60 groups across; 5,000 lines in an answer. A workbook may have every group, up to a million figures; a PDF 2,000 lines in one summary and 40,000 figures in all. What is over a bound is refused with the bound that was passed, and the page says what to choose instead. For the
   largest few there is `top`: the first groups of the order and one line for the rest, whose sums are exact too.
7. **A report has summaries beside its table.** A new presentation, `summary`, says the groups, the metrics, their labels and formats, the order, and whether a chart stands above. It is published with the report as the table is. On the page of a run the reader may choose other groups and metrics for it, of the columns the
   result has: that is looking at one's own rows in another way, it changes nothing for anybody else and is not saved.
8. **The files have them too.** The workbook of a run has a sheet for every summary before the sheet of the rows, whether the result is large or not. The PDF prints the summaries before the rows, and of a large result the summaries alone. The summaries of a file are those on the reader's page: the report's, or as the reader has turned them.
9. **A chart of a dashboard may draw groups.** A chart says that it is of the whole result, by a field and its period, all groups or the first few. A chart that does not say so draws the rows of the page, as it always did, and a dashboard nobody touches is what it was.
10. **The rule from now on**: the platform adds what the source says may be added, and computes nothing else.

## Alternatives

- **Let the source group.** The right answer for data that does not fit one result, and it stays possible: a source publishes the grouped dataset, as today. But every cut would again be somebody's work in another system, and for the sources that are a view or an API there is nobody to do it.
- **Group in the platform's database.** The rows are compressed parts there, so that a page and a file cost little. As rows of a table they would cost a million inserts for every run, to answer one question faster.
- **Group in the browser.** Twenty megabytes for a million rows, and numbers that are not exact unless every sum is written by hand a second time.
- **Make the summaries when the result is frozen.** It serves the published ones and not the one the reader asks for next, and it needs a place to keep them. If the time turns out too long, this is what to add.
- **An embedded analytical engine.** A second engine with its own numbers, memory and faults, for a sum over one table.

## Slices

| Slice | What |
|---|---|
| S30-A | The summary in the core, for small and large results; its route; its bounds; the measurement for docs/CAPACITY.md |
| S30-B | The presentation `summary` in the report and its editor; the page of a run: table, cross-tab, chart, and the reader's own choice |
| S30-C | The workbook and the PDF; schedules deliver them as they are |
| S30-D | The charts of a dashboard; the acceptance task in the browser; the manual |

M5 is accepted when this passes in the real browser in CI: a reader opens a published report whose result has more than a thousand rows, sees it in two levels of groups with subtotals, turns it into a cross-tab by a period, and takes the workbook; every sum is the one computed apart from the platform (task S1).

## Consequences

- A summary of a million rows reads all of them, every time it is asked for. Two are made at a time in one server, and others wait.
- A source that declares a metric as `sum` and whose totals are not the sums of its rows is found out by the first summary. `reporting-source-check` finds it before that.
- docs/PRODUCT.md's rule "平台只按指标声明的可加性做聚合" is what this ADR does; the sentence that the platform computes nothing goes.

## Questions for the product owner

1. **May a report show, as its own figures, sums that the platform made?** Recommended: yes, within decision 1 and held to the source's total by decision 3. The subtotals of a table are such sums already.
2. **How fast must a summary be?** ADR 0030 question 2. Recommended: at a million rows 95 of 100 within five seconds. Measured on 2026-12-25 (docs/CAPACITY.md): one summary 0.96 s, four in one request 1.46 s.

## The owner's answers (2026-12-25)

The owner was shown each question with its recommended answer and agreed to all of them, as recommended.

1. A report may show sums the platform made as its own figures, held to the source's total each time.
2. A summary of a million rows answers within five seconds, 95 of 100 (ADR 0030 question 2).
