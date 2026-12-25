# ADR 0020 · Scheduled reports and their delivery

Date: 2026-11-09. Status: **accepted** (built in S16-A, docs/S16A_SCOPE.md). ADR 0017's S16; it depends on S12 (roles and the audit, ADR 0018).

## Context

A person can freeze a report and export it when they ask. An enterprise reporting platform is also expected to produce a report on a calendar
(every Monday at 07:30 in Shanghai, the first of the month) and to tell some other system when it is ready. The platform's rules still hold:
the source product's authority decides every read, as of the moment of the read; who may do what is the bindings' (ADR 0016, ADR 0018); the
connections and anything else that reaches outside are the deployment's, never written through the API; nothing of a report's values leaves
the platform except to its owner.

Four things had to be decided: what a run is, as whom it acts, what a delivery carries and to whom, and how several servers share the work.

## Decision

1. **A run is the owner's own snapshot job, and optionally its export.** A schedule freezes a query of the published catalog (checked against
   the catalog when it is made, no row read) and, if asked, an export format. At each occurrence the scheduler calls `Service.SubmitSnapshot`
   with the schedule's query (its `as_of` set by the schedule's rule: the occurrence's date, the day before, or the query's own) under the
   Idempotency-Key `schedule:<run id>`, waits for the job, then `Service.SubmitExportFormat` the same way. The jobs are the owner's: the same
   admission, quotas and listing as the owner's own, cancellable by the owner. **An official issue is never scheduled**: an issue reserves a
   number at the source product and is a person's decision (ADR 0003); a schedule that issues would issue without one.
2. **A run acts as its owner's binding in force at the run.** Nothing of the person's session is kept: the scheduler asks the verifier for the
   identity's binding now (`Verifier.Bound`; with several bindings of the identity, one per client, only what all of them grant) and refuses
   the run (`refused`, `AUTH_SCOPE_DENIED`) when there is none or it no longer holds the product, and (`AUTH_ROLE_DENIED`) when it lacks
   `viewer`, the role a person needs to submit the same jobs. The source product decides the read as for any job (`PrepareRead`,
   `AuthorizeCurrent`), and a refusal there is the run's refusal. Making, pausing, resuming and deleting a schedule are a `viewer`'s too.
3. **A delivery is a notification, signed, to the deployment's one endpoint.** When a run ends, the scheduler POSTs to the endpoint the
   configuration names (`schedules.webhook.url`; https, plain http only to a loopback IP address for tests) a JSON notification: the run's and
   the schedule's ids, the owner (tenant, issuer, subject), the product, the occurrence, the outcome and its code, the ids of the snapshot and
   the artifact. No row, no query, no name. It is signed with HMAC-SHA256 over the exact body under a secret from the environment
   (`REPORTING_WEBHOOK_SECRET`), redirects are not followed, and a delivery the receiver cannot take now is retried with a doubling wait, at
   most six times. The receiver that wants the file reads it with the owner's own access (`GET /artifacts/{id}/content`), where the source
   authority is asked again. No route reads or writes the endpoint (ADR 0016's rule). Email, a file drop or a per-tenant endpoint are a later
   slice: each is another `Deliverer` behind the same notification.

   *Note, 2026-12-24 (ADR 0026, S25-A to S25-D).* When this was written the file ended with the source read, minutes after the run, and
   neither this decision nor the amendment below said so. Since S25-B2 a run's snapshot and file are kept for `retention.results`, 7 days by
   default, over a connection that declares `kept_results` and as far as the source product vouches; the run says until when (S25-C).
   Without the two, a delivery still arrives after its file has ended or shortly before.
4. **The store's locks and leases share the work.** Every server runs the scheduler. A due schedule is taken with `FOR UPDATE SKIP LOCKED`,
   its run inserted (unique per schedule and occurrence) and its next occurrence set in one transaction, and only when it has no open run: no
   occurrence runs twice, and after a downtime the missed occurrences are caught up once, by the oldest. Runs are advanced under a lease and a
   generation, as jobs are. A delivery is at least once: the run's id is the receiver's key.

## Consequences

- A person's schedule keeps working only while the person is bound and holds the product; an operator who removes a binding stops their
  schedules at the next run, which ends `refused` and is delivered as such.
- The jobs a schedule submits count against the owner's quotas (S04-D) like the owner's own; a schedule that runs into a quota fails that run
  (`QUOTA_EXCEEDED`) and runs again at its next occurrence.
- The application role never deletes (S04-A): a deleted schedule is a tombstone, and runs accumulate. Their retention is S16-B's.
- The webhook's secret is a deployment secret like the store's connection string: rotating it is a restart, rolled.

## Amendment 2026-11-11 (S16-B): email as a second deliverer

Decision 3 left email to a later slice, "another `Deliverer` behind the same notification". S16-B (docs/S16B_SCOPE.md) builds it, and the
decision holds as written; what follows fixes what it left open.

1. **An email carries the same notification, written for a person.** `delivery/email` sends, when a run ends, one text/plain mail with the
   subject `[IDP Reporting] 定时报表 <schedule name> · <outcome>` and a body that says the schedule's name, the occurrence, the outcome and
   its code, the run's and the schedule's ids, and a link to the console (`<console_url>/console/#schedules`), where the owner downloads the
   file with their own access, the source authority asked again. The name may appear here, unlike in the webhook: the recipient is the owner,
   who wrote it. **No row, no query, no attachment, no artifact content**: the file is read through the platform under the owner's authority,
   as decision 3 says of the receiver. The subject is RFC 2047 encoded and the body base64, so nothing the person wrote reaches a header as it is.
2. **The recipient comes from the bindings file, and from nowhere else.** A binding gets an optional `email`: one address, an RFC 5322
   addr-spec of printable ASCII, at most 254 characters, validated at load as the other fields of a binding are (`identity/accessjwt`), read
   through the verifier in force (`Verifier.Emails`), so that a reload changes it as it changes what a run acts as. No route writes it (ADR
   0016's rule) and no notification carries it. A run whose owner's bindings name no address gets no mail, and the scheduler records nothing
   special for it: the delivery is `delivered` without a mail, and the webhook, if configured, still goes. With several bindings of the
   identity, the mail goes to each distinct address they name, at most four (sorted, the first four).
3. **Configuration under `schedules.email`**: `host` (required), `port` (default 587), `from` (required, an addr-spec), `username`
   (optional), `starttls` (default `true`; `false` only together with `loopback_plain: true`, which allows plain SMTP to a loopback IP address
   for tests, as the webhook's `loopback_http`), `timeout` (default 10 s, at most 30), `console_url` (required: the https base the links use;
   `http://` only to a loopback IP address with `loopback_plain`). The password is the environment's `REPORTING_SMTP_PASSWORD`, required
   with a username and refused without one, never in the file. The implementation is the standard library's `net/smtp`: STARTTLS through
   `smtp.Client.StartTLS` with `tls.Config{ServerName: host}` (a server that does not offer it gets nothing, and the attempt is `unreachable`),
   SASL PLAIN only over TLS or to loopback. One `Deliver` is one SMTP session and one attempt; the scheduler's policy retries it as it retries
   the webhook: a 4yz reply is `throttled`, no reply (the connection, TLS, the timeout) `unreachable`, both retried; a 5yz reply (the sender,
   a recipient or the credentials refused) is `rejected` and not.
4. **Composition.** When both `schedules.webhook` and `schedules.email` are configured, the scheduler gets one fan-out deliverer
   (`delivery.Multi`) that attempts each, every one of them whatever the others answered, and reports failure if any failed (the outcome that
   is retried, when there is one), so that the scheduler's one retry covers both; a retry repeats every deliverer, and a delivery stays at
   least once by the run's id, to each of them. A deliverer that is not configured is simply absent. Nothing else in the scheduler changes.
5. **Logging**: one `delivery` line per deliverer and attempt, with the run's and the schedule's ids, the deliverer's word (`webhook`, `email`),
   its outcome and status, and the delivery's state after the attempt as a whole; never the address, the name or the body.

The runs' retention, which the consequences above gave to S16-B, is a later slice's, as is a per-tenant endpoint.

## Amendment 2026-11-11 (S16-C, S16-D): an endpoint per tenant, the runs' retention, and a schedule the team shares

The functional review of 2026-11-11 found the delivery a skeleton: one endpoint for the whole deployment, runs that accumulate for ever, and no
way for a second person to receive a report somebody else defined. The first amendment built the email; this one decides the rest. Decisions
1 to 4 hold as written.

1. **An endpoint per tenant (S16-C).** `schedules.webhook` gains `tenants`: at most 64 entries `{tenant, url, secret_env, timeout,
   loopback_http}`, a tenant at most once. A run of a listed tenant is notified to that tenant's endpoint **and to no other**; the
   deployment's `url` becomes the endpoint of the tenants that are not listed, and may be left out when the deployment wants none (a tenant
   without an endpoint gets no webhook, as a deployment without one does today; the email is not affected). The signing secret of a tenant's
   endpoint is the environment variable its entry names (`secret_env`: `REPORTING_WEBHOOK_SECRET_` and 1 to 32 upper-case letters, digits or
   underscores; 32 to 1024 bytes; required at the step `secrets`; never shown). Two entries may not name the same variable, and none the
   deployment's `REPORTING_WEBHOOK_SECRET`: a receiver that could sign as another tenant's would defeat the separation. The notification,
   its signature, the retries and the outcome words are unchanged: only the endpoint is chosen, by the run's tenant, matched exactly as the
   token's tenant is. No route reads or writes an endpoint (ADR 0016); they change with a restart, like the connections. The
   administrator's read-only view (S18-B) says of its **own** tenant whether it has an endpoint of its own and that endpoint's host, and
   nothing of another tenant's; the `delivery` log line still names no endpoint.
2. **The runs' retention (S16-C).** A run that has ended and whose delivery is settled (`delivered`, `failed` or none) is deleted by the sweep
   once it ended more than `schedules.run_retention` days ago (default 90, 7 to 3650), except the newest run of a schedule that is not
   deleted, so that a schedule always shows when it last ran; a deleted schedule (a tombstone) goes with its last run. It is a step of the
   sweep under the sweep role, as the expired jobs' results are: the application role still never deletes (S04-A). What a run produced has
   its own, shorter life (the source read's expiry and the sweep's grace), and the audit keeps `schedule.run` for every run (append-only):
   the retention removes the row that showed the delivery's attempts and nothing else. The memory store keeps the same rule, so that the
   store contract is one.
3. **A schedule the team shares, and each subscriber's own run of it (S16-D).** People want a report somebody else defined to arrive for
   them too. Sending one person's file to another would break the platform's first rule (the source decides every read for the person who
   reads), so a shared schedule sends nobody anything of another person's. It is a **definition** in the tenant's shared space (ADR 0018
   decision 2), and every person who **subscribes** to it gets, at each occurrence, **a run of their own**: their snapshot job and their
   export under their binding in force, their quotas and the source's decision for them, exactly as if they had made the schedule
   themselves (decisions 1 and 2 apply to the subscriber). Two subscribers may therefore get different rows, or one of them a refusal: each
   is the source's answer for that person.
   - A shared schedule is made, paused, resumed and deleted by a `publisher`. It needs no second person's approval, unlike a design's
     publication: it carries no data, nothing runs until somebody subscribes, and every run is authorized for its subscriber. Every `viewer`
     of the tenant who holds the product reads it.
   - A `viewer` subscribes and unsubscribes **themselves** (`PUT` and `DELETE /team/schedules/{id}/subscription`); no route names another
     person. A subscription counts against the person's `schedules.per_identity` as a schedule of their own does, and a shared schedule has
     at most 200 subscribers. A listing says of each shared schedule whether the caller is subscribed and how many are, never who.
   - For a due shared schedule the scheduler starts one run per subscriber in the transaction that takes the occurrence (unique per
     schedule, occurrence and subscriber) and advances each as any run. A run is its subscriber's: listed among their runs, cancelled by
     them, recorded in their audit, mailed to their address, notified with their subject to their tenant's endpoint.
   - The store: `schedule_subscriptions` (the schedule, the identity, since when; the application role inserts and marks one ended, never
     deletes), the runs' uniqueness widened by the subscriber, row-level security as for an identity's rows (a subscription is its
     subscriber's row; the shared schedule's row is the team's, read by the tenant as the team's designs are), and the audit's actions
     `schedule.subscribe` and `schedule.unsubscribe`.
   - The console's 定时 page gets the 我的 / 团队 switch the template centre has: the team's schedules with 订阅 and 退订 and the caller's own
     runs of each; a publisher's 设为定时 can make the schedule the team's.
   An official issue is still never scheduled (decision 1), shared or not.
4. **Not decided here.** A file drop (SFTP, an object-store prefix) as a deliverer; the file attached to the mail (decision 3 and the first
   amendment: never); a subscription made for another person or for a group; a sender address or an SMTP server per tenant; a chat tool as
   a deliverer (the webhook's receiver can be one).

Slices: **S16-C** is items 1 and 2 (the server, its configuration, the sweep, the administrator's view; no other console change). **S16-D** is
item 3 (the core, both stores, a migration, the API, the console), after S16-C and after the console slices in flight. S16-C was built on
2026-12-25, after M5 (ADR 0030), and docs/S16C_SCOPE.md says what it made precise; S16-D is not built.

**The owner's answer (2026-11-11).** Items 1 to 3 are contract-level (the separation between tenants' endpoints, what the platform keeps of
its runs and for how long, who receives what), so they are the product owner's own decisions (CODING_STANDARDS.md), and engineering's text
above was a recommendation until the owner answered. They were put to the owner as one question: all three as recommended (a listed
tenant's notifications to its own endpoint and to no other; ended runs deleted after 90 days by default; a shared schedule run once for each
subscriber under that subscriber's own authorization), or items 1 and 2 without the shared schedules, or nothing until ADR 0026's slices
have landed. The owner chose all three as recommended. ADR 0026, accepted the same day, gives a scheduled run's snapshot and file a life of
days (its class of kept results); item 2 is about the run's row and its delivery attempts, not about its file, and does not change.
