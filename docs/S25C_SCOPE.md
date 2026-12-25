# S25-C · The views say until when

2026-12-23. The fourth slice of ADR 0026 (docs/ADR_0026_RESULT_LIFETIME.md, decision 8). S25-A, S25-B1 and S25-B2 made a result outlive
the read it was frozen from; until now nothing said for how long: a kept file was served, its job's view said that it had not expired,
and a person learned the time by missing it. This slice says it: in the views, on the console's three lists, in the workbook itself,
and, for an administrator, which connections declare that they keep results.

What a deployment sees of this slice, also when no connection keeps anything:

- a new field `result_expires_at` in the job view, the issue register and a schedule's runs, and `expired` on a schedule's runs;
- 可查看至 / 可下载至 under the buttons of a result; a scheduled run whose results are over says 已过期并清除 and no longer offers buttons
  that could only be refused;
- a new field `kept_results` in the administrator's configuration, and a column for it on 数据源与绑定.

No SQL migration, no change of the source protocol, no change of who may read what.

## What

C1 · **The job view and the issue register** (`JobView`, `IssueView`). `result_expires_at` is the expiry the job froze for its result
(`Job.ResultEnd`): RFC 3339, UTC, whole seconds, rounded down, so that it never names a second in which the result is not there.

- It is there for a job that succeeded and whose result is served, and for no other: not for a job that is queued, running, failed or
  cancelled, never beside `expired`, not for a job that retention reduced.
- It is not there for an issue whose document the source product cancelled: the file is refused from then on (S24-A), so a time would
  promise what is not given. The cancellation takes this one field away and changes nothing else of the record.
- It is a time and not an authorization. The listing answers it without asking the source, as it answers `expired`; every read of the
  result still asks.

C2 · **A schedule's runs** (`RunView`). A run that succeeded says `expired` and `result_expires_at` of its last job: the export's, or the
snapshot's when the schedule asks for no file. Both are kept results of one class made from one read, so they end together.

- The time is read from the job and not copied into the run: a run's row has no such column, and a copy could disagree with what is
  served. The jobs of a page of runs are read in one statement (`Repository.JobsByID`, new: at most 100 ids, the identity's own alone,
  under the row-level policies like every read of the identity).
- A run that says it succeeded and whose job is missing, another owner's or not succeeded fails the page closed (`INTEGRITY_FAILURE`), as
  the listings of jobs and of issues do. A job that retention reduced is still there: its run says `expired`.
- The delivery of a run's end (webhook, email) is unchanged and carries no time.

C3 · **The console.** The task list, the issue register (the page and the studio's dialog, one rendering) and a schedule's runs show the
time under the buttons: 可下载至 for a file, 可查看至 for a snapshot, in the browser's own time zone.

- The console shows the server's time and does not judge it by its own clock: no button disappears because the browser's clock is ahead.
- It is strict, as with `expired`: a time that is not UTC to the second, or that stands on a result that is over or was not made, makes
  the answer one the console cannot verify.
- A refreshed task takes the time of the new answer alone. A task whose result is over, or that the source now refuses, keeps no time
  from an earlier answer.

C4 · **The workbook's Metadata sheet.** `expires_at` is until when that file is served. It was its snapshot's expiry, which for a kept file
made from a working snapshot is days too early. For a file that ends with its snapshot the two are one value, and the bytes are what
they were.

C5 · **The demo vouches when asked.** `reporting-demo -scope-lifetime 24h` makes both simulators vouch for the scope of their reads, in
memory and over PostgreSQL. 0 is the default: the demo behaves as before.

C6 · **The administrator's view.** Each connection says `kept_results`: what the operator declared for it (`KeepingAdapter`, an optional
capability of an adapter; the adapter `http` has it). It is false for an adapter without the option. It does not say whether the product
vouches: each read says that of itself.

C7 · **The baseline task** T12 (定时报表 → 运行记录 → 下载结果): 3 clicks and 1 page switch, held by CI (docs/UX_BASELINE_S07.md). The manual
says how long results are kept, and no longer says that the task list is the session's, which had not been so since S07-C.

## Not in this slice

- docs/API.md's "Retention" as a whole, docs/OPERATIONS.md and docs/SECURITY_REVIEW.md (S25-D). This slice adds to API.md the section
  about its own field.
- A time in a delivery's notification or email.
- 下载 on a cancelled document in the register: the console still offers it and the server refuses it, as since S24-A.

## Known

- The manual's figures were not retaken. `scripts/manual_screens.sh` stops at its seventh figure: it types a company the person does not
  have and waits for the refusal, and the company picker (S19-B) no longer lets one be typed. It stops the same way on the code before
  this slice. The figures of the task panel therefore do not show the new line.

## Evidence

- `integration`: the lifetime contract, on the memory store, over the protocol and on PostgreSQL: every view of a job (its poll, the
  listing, the register) says one time and the store's own; a working snapshot says its read's, its export the later one; both say that
  they are over once they are, and name no time; the workbook's `expires_at` is its file's. `jobs_by_id_are_the_identitys_alone` holds
  `JobsByID` on both stores (another subject, issuer or tenant reads nothing; absent ids are left out; bounds).
- `reporting`: `TestAScheduledRunsResultsAreKeptWhenTheSourceVouchesForTheScope` (a run's time with and without a vouching source, under
  a revocation, once over and after the sweep), `TestCancelIssueAsksTheProductThenRecordsTheReceipt`.
- `server`: `TestAConnectionThatDeclaresKeptResultsServesAnExportAfterItsRead`,
  `TestTheAdministratorSeesWhichConnectionsDeclareKeptResults`.
- The console's DOM tests: the task list, the register, the runs and the administrator's page, and the answers each refuses.
- Five Go tests that existed were changed. Four of them hold that a cancellation leaves the record as it was: they now also ask that the
  time is there before it and gone after it. One listed the keys a job view may carry. In
  the DOM tests, one that turned a finished job into a running one now takes its time away too, and the administrator's page has a
  column more.
- Every Go package passes, the integration tests against PostgreSQL 16 and the object-store tests against a local S3-compatible server;
  the packages this slice changes pass under the race detector, the integration tests again against PostgreSQL. Of the 251 console tests
  250 pass and one skips (it needs a server without the PDF renderer). The five browser scripts of CI pass in a headless Chrome (run side
  by side, not through `ci_browser_evidence.sh`).
