# S16-C · A webhook endpoint per tenant, and how long the runs of scheduled reports are kept

2026-12-25. Items 1 and 2 of ADR 0020's second amendment (docs/ADR_0020_SCHEDULED_REPORTS.md), which the product owner accepted on 2026-11-11 and which waited for M5 (ADR 0030). Item 3, a schedule the team shares (S16-D), is not in
this slice; most of its use came with S28-E.

What a deployment sees when it upgrades: migration 027, `reporting-migrate roles --sweep-role …` once more, and **the first sweep deletes every run that ended more than 90 days ago**, except the newest of each schedule. Nothing changes in
where notifications go until the configuration names a tenant.

## What

- **`schedules.webhook.tenants`** (docs/DEPLOYMENT.md): at most 64 entries `{tenant, url, secret_env, timeout, loopback_http}`. The runs of a listed tenant are notified to its own endpoint, signed with its own secret, and to no other. The
  deployment's `url` serves the tenants that are not listed; left out, they have no webhook. The email is not affected.
- **`schedules.run_retention`** and `reporting-migrate sweep --run-retention-days`: 90 days, or 7 to 3650. The sweep deletes a run that has ended and whose delivery is settled once it ended longer ago than that, but not the newest run of a
  schedule that is there. A deleted schedule goes with its last run.
- **The administrator's view** adds `webhook_own`: whether the endpoint of the caller's tenant is its own. The console's page 数据源与绑定 says so in its line 推送. No other change of the console.
- **The log**: a `delivery` line of the webhook says `endpoint`, `tenant` or `default`; the start line says `webhook_tenants`, how many tenants have their own; the `sweep` line says `runs` and `schedules`. `check-config` counts the endpoints
  and how many of their secrets are set.

## Made precise

1. **A tenant that no connection names is refused** at the start and by `check-config`. A misspelt tenant would otherwise leave the real one with the deployment's endpoint, which is what its entry is there to prevent.
2. **Two endpoints may not sign with one secret**, whatever their variables are called: compared at the start, not only the names. Two tenants may have the same address.
3. **The timeout and the loopback switch are each endpoint's own.** An entry without them has the defaults, not the deployment's; without `url` the section's own two are refused, since they would mean nothing.
4. **A tenant without an endpoint has runs without a delivery** (`none`), as a deployment without a webhook has. With an email configured the run is mailed and its delivery is the mail's.
5. **A delivery still owed when its endpoint is taken out of the configuration** goes where the tenant's runs go from then on: to the deployment's endpoint, by mail, or, when there is neither, nowhere: it is then settled `failed` at the
   next pass, with no attempt.
6. **A variable of a tenant's webhook cannot be PHI's key** (`phi.auth_env`), like the server's other secrets.
7. **What is kept of a schedule that is there**: its newest run by occurrence, however old, also when it is paused. A run whose delivery is still owed is not deleted, whatever its age.
8. **A deleted schedule** that never ran, or has no run left, goes once it was deleted longer ago than the retention. Its idempotency key is then free; until then a request under it answers as before.
9. **The retention of `reporting-migrate sweep` is its flag's**, not the server's configuration's, as the grace is: the command does not read that file. A deployment that keeps the runs longer says it in both places.

## Not in this slice

- S16-D. A sender address or an SMTP server per tenant. A file drop as a deliverer.
- A retention per tenant or per person.
- Changing an endpoint without a restart, or by a route (ADR 0016, ADR 0021).

## Evidence

- `delivery/webhook/tenants_test.go`, `delivery/delivery_test.go`: six tenant names against two endpoints and a third, with and without the deployment's; each receiver checks with its own secret; a refusing endpoint is not replaced by
  another; refused compositions.
- `server/tenant_delivery_test.go`: three tenants in the production server from the schedule to the receivers, with and without the deployment's endpoint; the delivery lines, the log and each administrator's view; 19 refused sections, 6
  refused sets of secrets; the bounds of the retention, among them a number of days that would wrap around; the server's own sweep; `check-config`.
- `integration/run_retention_test.go`, on the memory store and on PostgreSQL: which runs and schedules go and which stay, dry run and sweep alike; four sweeps at once; migration 027 up, down and refused. `integration/migrate_test.go`: the sweep
  role under row-level security deletes them, and is refused before anything changes when it lacks the new rights. `integration/plan_test.go`: with 40,000 runs the statement takes them in the order of its index and does not sort them. 200,000 runs were swept in 6.5 s
  (docs/CAPACITY.md, "The runs of scheduled reports").
- Not tried: a real receiver of a tenant. The receivers of the tests are on the loopback address.
