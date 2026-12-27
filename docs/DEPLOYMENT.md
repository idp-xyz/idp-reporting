# Deploying the server (S05-A)

`reporting-server` (`cmd/reporting-server`, package `server`) is the production composition of the platform: one strict configuration file, secrets from files
and the environment, and the adapters a host registers, turned into a running server with health and readiness endpoints, JSON logs that carry counts and codes
only, an atomic reload of the issuer files and a graceful shutdown. It is a mechanism with its qualification, **not a production admission**: `GET /capabilities`
says `production_approved: false` whatever the configuration says (there is no configuration field for it; changing it is a code change after the admission
decision), and the repository contains no adapter written for any one source product: since S19-A a product connects through the generic adapter `http`
(docs/SOURCE_HTTP_PROTOCOL.md). The go-live checklist at the end says what is done, what the operator does and what is open.

## The command and the host's `main`

```
reporting-server check-config -config FILE   # offline: parses and validates the file, the files it names, the JWKS, the bindings, the cursor keys, the quotas; prints counts, never a value
reporting-server check-connections -config FILE   # asks each directly read database whether its account can only read, sends each request of a directly read API once (S31-E), and says whether each dataset of a file fits (S31-A); needs the passwords and keys
reporting-server run -config FILE            # start, serve, drain
reporting-server version                     # the binary's version and the schema version it needs
```

The shipped command registers **two adapters**. `http` (S19-A, `adapters/httpsource`) is the platform's generic source adapter, which speaks the reporting source
protocol (docs/SOURCE_HTTP_PROTOCOL.md) to a product that implements it. `direct` (S31-A, `adapters/direct`) reads a business database itself with an account that
can only read, asks a system's API itself (S31-E), or reads the tables that people keep in the platform (S31-F) ("Reading a database directly" below). Both are the platform's own reviewed code and not simulators; any other adapter name in
the file stops `run` at the adapters step with `the adapter "X" of integration "Y" is not registered`. A host that has an adapter of its own (Go code of
its own review) builds its own command; the whole of its `main` is:

```go
package main

import (
	"os"

	"idp.local/reporting/server"
)

func main() {
	reg := server.DefaultRegistry()  // the http adapter
	reg["my-product"] = myProductFactory // func(options json.RawMessage, getenv func(string) string) (reporting.Adapter, error)
	server.Main(os.Args, reg)
}
```

`options` is the connection's `options` object from the configuration, untouched and never logged; the factory reads its own secrets from `getenv` by names the
host chooses, and its error is never shown (the start line says which connection failed). The contract simulators are test fixtures: they report themselves as
simulators (`IsSimulator()`), and `Run` refuses a registry entry that returns one unless the configuration says `"allow_simulator": true`, which the example below
does not contain; with it, `/capabilities` states the profile as `simulated:<profile_label>`.

**The data class of an adapter** (S08-A, ADR 0012 decision 6). Every result says where its data comes from (`evidence.data_class`, the catalog's entries, the
footer of a PDF, the `Metadata` sheet of a workbook) in the word of the connection's adapter: `contract-simulator`, `manual-entry` or `business-data`. An adapter of
a source product needs to do nothing: one that says no class serves `business-data`, as the `http` adapter does. An adapter says another class by implementing
`DataClass() string` (`reporting.ClassedAdapter`); the word is read once, at start, and a word outside the three refuses the start. An adapter that reports itself a
simulator, by `IsSimulator()` or by the class `contract-simulator`, needs `allow_simulator`; one that says `IsSimulator()` without the class `contract-simulator`
refuses the start, so that a simulator's data is never labelled a source product's. A wrapper around an adapter (one that embeds only `reporting.Adapter`) hides the
word of what it wraps, like every other optional capability, and must say it itself.

Exit codes of `run`: **0** a clean drain, **1** a refused start (or a runtime failure of the listener), **2** a drain that ran out of `shutdown_grace`.

## The configuration file

One JSON file, at most 256 KiB, valid UTF-8, one document. It is strict: an unknown field, a field spelled with another case, a repeated key (at any depth, the adapters'
`options` included), `null`, data after the document and a nesting deeper than 12 are refused. **No secret is in it**: a field named like a secret (a name with
`dsn`, `password`, `secret`, `token`, `credential`, `passphrase`, or ending in `key`, other than the schema's own `…_key_file`/`cursor_key_files`) is refused with
its own text, in the file and inside `options`. Every duration is a whole number of **seconds**; every path is absolute and clean. A refusal names the field and
the rule and never repeats a value of the file.

```json
{
  "listen": "0.0.0.0:8443",
  "tls_cert_file": "/etc/reporting/tls/server.crt",
  "tls_key_file": "/etc/reporting/tls/server.key",
  "max_in_flight": 128,
  "workers": 2,
  "shutdown_grace": 30,
  "store": { "pool_max_conns": 0 },
  "object_store": { "endpoint": "https://s3.example.com", "bucket": "reporting-artifacts", "region": "us-east-1", "ca_file": "/etc/reporting/tls/object-store-ca.pem" },
  "issuer": {
    "issuer": "https://idp.example.com",
    "audience": "reporting-api",
    "required_scope": "reporting.read",
    "max_token_lifetime": 900,
    "jwks_file": "/etc/reporting/issuer/jwks.json",
    "bindings_file": "/etc/reporting/issuer/bindings.json"
  },
  "cursor_key_files": ["/etc/reporting/keys/cursor-2026-11.key", "/etc/reporting/keys/cursor-2026-08.key"],
  "connections": [
    { "tenant": "acme", "integration": "erp-finance", "source_tenant": "acme-prod", "adapter": "http",
      "options": { "base_url": "https://erp.internal/reporting", "ca_file": "/etc/reporting/tls/erp-ca.pem", "auth_env": "REPORTING_SOURCE_ERP_AUTH", "issuance": "rows", "companies": true } }
  ],
  "quotas": { "jobs_in_flight": 8, "stored_results": 512, "admissions_per_hour": 120, "queries_in_flight": 4, "stored_rows": 5000000 },
  "retention": { "sweep_interval": 0 },
  "profile_label": "staging-eu",
  "sign_in": {
    "authorization_endpoint": "https://idp.example.com/oauth2/authorize",
    "token_endpoint": "https://idp.example.com/oauth2/token",
    "client_id": "reporting-console",
    "redirect_uri": "https://reporting.example.com/console/",
    "scope": "openid reporting.read"
  }
}
```

(`TestDeploymentExampleIsAValidConfiguration` parses this block with the production loader.)

### Reference

| Field | Default | Bounds and rules |
|---|---|---|
| `listen` | required | `host:port`. A host that is not a loopback IP (an empty host, `0.0.0.0`, a name) needs TLS. |
| `metrics_listen` | none (off) | `host:port` of the Prometheus listener (see "Metrics" below). A loopback IP only, never the port of `listen`. |
| `tls_cert_file`, `tls_key_file` | none | Both or neither. TLS 1.3 only (a TLS 1.2 client is refused at the handshake). The certificate must be valid when the server starts; the key is a secret file. |
| `allow_plain_loopback` | `false` | Plain HTTP, accepted only with no certificate and a loopback IP `listen` (a host behind a trusted local proxy). Contradictory with a certificate. |
| `allow_simulator` | `false` | Lets `Run` accept adapters that are contract simulators. Not for production. |
| `read_header_timeout`, `read_timeout`, `write_timeout`, `idle_timeout` | 5, 25, 25, 30 | 0 (default) or 1..300 seconds. |
| `max_header_bytes` | 16384 | 0 (default) or 1024..1048576. |
| `max_in_flight` | 128 | 0 (default) or 1..4096 (`httpapi.WithMaxInFlight`; beyond it a request is 503 `OVERLOADED`). |
| `workers` | 2 | 0 (default) or 1..32 worker loops in this process. |
| `shutdown_grace` | 30 | 0 (default) or 1..600 seconds; `TimeoutStopSec` of the unit must be above it. |
| `store.pool_max_conns` | 0 | 0 (the default pool, 8 raised to workers+2) or workers+2..100, as `OpenProduction` checks it. A connection string that also names `pool_max_conns` is refused at start. |
| `object_store.endpoint`, `.bucket` | none | As S04-E (`docs/OPERATIONS.md` "Object storage"). Absent section: artifact files stay inline in the rows. |
| `object_store.region`, `.ca_file`, `.loopback_http` | `us-east-1`, none, `false` | `loopback_http` allows `http://` on a loopback IP, for qualification only. |
| `issuer.issuer` | required | `https://` URL. |
| `issuer.audience`, `.required_scope` | required | Exact match. |
| `issuer.max_token_lifetime` | required | 1..3600 seconds. |
| `issuer.token_profile` | `rfc9068` | How the issuer writes its access tokens (ADR 0040): `rfc9068` (`typ` `at+jwt`, the scope as the text `scope`) or `hydra` (Ory Hydra: `typ` `JWT`, the scope as the list `scp` or the text). See "Browser sign-in", "Ory Hydra". Changed by a restart, not by a reload. |
| `issuer.jwks_file`, `.bindings_file` | required | The public keys (at most 64 KiB, 16 RSA keys of 2048..4096 bits, e=65537) and the list of `{subject, client_id, tenant, integrations[, roles][, email][, companies]}` (`roles`, S12-A, ADR 0018: 1..6 of `viewer`, `designer`, `publisher`, `issuer`, `administrator`, `modeler` (S31-B: who makes the datasets of directly read products); absent: `viewer, designer, publisher, issuer`, the rights before roles; `email`, S16-B: one address, an RFC 5322 addr-spec of printable ASCII, at most 254 characters, where the person's scheduled runs' ends are mailed when `schedules.email` is configured; absent: no mail; `companies`, S31-A: which companies the person may read of each product that is read directly, see "Reading a database directly") (strict, at most 4096). Re-read by a reload. |
| `cursor_key_files` | required | 1..4 files, newest first; each holds one key, hex or base64 (a text valid as both is read as hex), 32..64 bytes; two files may not hold the same key. |
| `connections` | required | 1..256 entries `{tenant, integration, source_tenant, adapter, options}`; `(tenant, integration)` unique; `~fill` is the platform's own name (ADR 0041) and refused as an `integration`; `adapter` names a registry entry (in the shipped command `http`, "Connecting a source product over HTTP" below, and `direct`, "Reading a database directly" below, each with its `options`). |
| `quotas.*` | 8, 512, 120, 4, 5000000 | `jobs_in_flight` 1..1000, `stored_results` 1..100000, `admissions_per_hour` 1..100000, `queries_in_flight` 1..64, `stored_rows` 1..1000000000 (S29: the rows of large results, of their files and of the platform's own large reads that one person holds); 0 is the default of each. `stored_results` counts an identity's unexpired snapshots and export files, not the files of issued documents (ADR 0026 decision 7, S25-B1); its default was 64 while every result ended with its read, and it is set together with `retention.results`: an export kept for a week holds its slot for a week. A deployment that issues in batches (S24-B) raises `admissions_per_hour` to what a batch needs: each document is one admission, and so is the snapshot, so 120 is one batch of a hundred an hour. |
| `retention.sweep_interval` | 0 (off) | 0 or 60..604800 seconds. See "The sweep" below. |
| `retention.grace`, `.batch` | 24 h, 500 | `grace` 0 (default) up to 10 years in seconds; `batch` 0 (default) up to 10000. |
| `retention.reconcile_interval` | 23 h | 0 (default) or 1..2592000 seconds: for how long a reconciliation of the object store that left nothing behind settles the bucket for the sweep loop (S25-B1; docs/OPERATIONS.md "The sweep and the reconciliation"). The reconciliation lists the whole bucket, which holds every file that is kept, so it is not done at every sweep: it is done when no reconciliation began within the interval, and at once after a sweep that left objects behind or did not complete. A value well under `sweep_interval` (1 is the least) makes every sweep do it. `reporting-migrate sweep` has the same rule (`--reconcile-every`). |
| `retention.results`, `.issued` | 7 days, 10 years | How long a result is kept after the source read it was made from has expired (ADR 0026, S25-A), in seconds: `results` for export files and the snapshots of scheduled runs (0 for the default, or 60..31622400), `issued` for the files of issued documents (0 for the default, or 60..3153600000). Nothing is kept beyond the scope the source vouches for: with a source that declares none, and through a connection that does not declare `kept_results` (S25-B2, "Connecting a source product over HTTP"), every result ends with its read, whatever these say. They are the deployment's: one value of each for every connection. A change applies to the jobs admitted after it. |
| `pdf.typst`, `.sha256`, `.fonts` | none | All three or none (the pinned Typst and the only fonts PDF export may use). |
| `layout_directory`, `dashboard_directory`, `template_directory`, `background_directory` | none | Private single-process directories (mode 0700, owned by the user the server runs as), as in the demo. They are **per process**: two servers do not share them. |
| `design_store` | `directories` | `directories` (the four private directories above, one server each) or `database`: every design (layouts, dashboards, templates, backgrounds, images) in the platform's store, table `designs` (migration 011), shared by every server on it; the four directory fields must then be absent, and the four features are on. See "Several servers" below (S11-B, ADR 0017). |
| `embed_origins` | none | `{integration: [origin]}`, validated as `embedding.New` does (https origins only here); every integration must be served by a connection. |
| `profile_label` | `unqualified` | 1..64 printable ASCII characters, shown in `/capabilities`. |
| `sign_in.authorization_endpoint`, `sign_in.token_endpoint` | none (the section is off: the console shows its paste form alone) | The console's browser sign-in (S15-A, ADR 0019; "Browser sign-in" below). `https://host[:port]/path`, no user, query or fragment. The browser is sent to the first; the server exchanges the code at the second. |
| `sign_in.client_id` | required with the section | 1..256 printable ASCII characters without a space: the client registered at the provider. A confidential client's secret is the environment's (`REPORTING_SIGN_IN_CLIENT_SECRET`), never a field. |
| `sign_in.redirect_uri` | required with the section | Exactly the URI registered at the provider, which must be the console's page: `https://host[:port]/console/`, no query or fragment. Sent unchanged in the authorization request and the exchange. |
| `sign_in.scope` | required with the section | 1..512 characters, scope tokens separated by one space (`openid` and whatever the provider needs to put the platform's `issuer.required_scope` in the access token). |
| `sign_in.paste_fallback` | `false` | `true` keeps the paste-a-token form under the sign-in button (ADR 0019: for a break-glass procedure; the API accepts any valid token either way). |
| `sign_in.ca_file` | none (the system's roots) | PEM file of the CA that vouches for an `https://` token endpoint; it replaces the system's roots for that endpoint. |
| `sign_in.loopback_http` | `false` | Allows `http://` for an endpoint or the redirect URI on a loopback IP, for qualification only. |
| `sign_in.timeout` | 10 | 0 (default) or 1..60 seconds for one exchange at the token endpoint (connection, TLS, request and answer). |
| `schedules` | none (off) | S16-A (docs/S16A_SCOPE.md): present, the routes under `/schedules` and the scheduler in this server are on. Every server on the store may run it: the store gives each run to one of them. |
| `schedules.poll_interval`, `.per_identity` | 30, 20 | `poll_interval` 0 (default) or 5..300 seconds between two passes; `per_identity` 0 (default) or 1..200 schedules an identity may hold. |
| `schedules.run_retention` | 90 | S16-C (docs/S16C_SCOPE.md): the days a run that has ended is kept, 0 (default) or 7..3650, by the sweep loop of this server. `reporting-migrate sweep`, which is what sweeps a production store, does not read this file: it takes `--run-retention-days`. Say the same in both. |
| `schedules.webhook.url`, `.timeout`, `.loopback_http` | none, 10, `false` | The endpoint every run's end is delivered to, except the runs of the tenants listed in `tenants`; may be left out when `tenants` is there, and then the other tenants have no webhook: `https://` without user information or fragment (`loopback_http` allows `http://` to a loopback IP address, for tests only); `timeout` 0 (default) or 1..30 seconds per attempt. The secret is `REPORTING_WEBHOOK_SECRET`. |
| `schedules.webhook.tenants` | none | S16-C: the tenants with an endpoint of their own, at most 64 of `{tenant, url, secret_env, timeout, loopback_http}`. The runs of such a tenant are delivered there and nowhere else. `tenant` must be the tenant of a connection, each at most once; `url`, `timeout` and `loopback_http` follow the rules of the row above, for this endpoint alone; `secret_env` is the **name** of the environment variable that holds its signing secret, `REPORTING_WEBHOOK_SECRET_` and 1..32 of `A-Z 0-9 _`, a different one for each tenant. |
| `schedules.email.host`, `.port`, `.from` | none, 587, none | S16-B (docs/S16B_SCOPE.md, ADR 0020's amendment): every run's end is also mailed to its owner, at the `email` of the owner's bindings (none: no mail, and nothing recorded of it). `host` is the SMTP server, a name or an IP address without a port; `from` the sender, one address (RFC 5322 addr-spec, printable ASCII, at most 254 characters, no display name). Either deliverer, both or neither may be configured; with both, one attempt tries both and a failure of either is retried. |
| `schedules.email.username` | none | The SMTP user (SASL PLAIN, sent only over TLS or to a loopback IP address): 1..256 printable ASCII characters without a space. Its password is `REPORTING_SMTP_PASSWORD`, required with it and refused without it. |
| `schedules.email.starttls`, `.loopback_plain` | `true`, `false` | STARTTLS is required: a server that does not offer it gets no mail (the attempt is `unreachable`), and the certificate is checked against the host's roots for `host`. `starttls: false` sends in the clear and is accepted only with `loopback_plain: true` and a loopback IP `host`, for tests. |
| `schedules.email.timeout` | 10 | 0 (default) or 1..30 seconds for one attempt, the connection to the server's last reply. |
| `schedules.email.console_url` | required with the section | The console's base the mail links to (`<console_url>/console/#schedules`, where the owner downloads the file with their own access): `https://host[:port][/path]`, no user information, query or fragment; `http://` only to a loopback IP address, with `loopback_plain`. |
| `phi` | none (off) | L2 (docs/L2_SCOPE.md, ADR 0035; "Labels and PHI" below): the PHI that draws and prints the labels designed here (L4: with every print it is handed the label). Without the section nobody has labels, and the page says so. |
| `phi.url` | required with the section | PHI Control's address: `https://` without user information, query or fragment (`loopback_http` allows `http://` to a loopback IP address, for tests only). |
| `phi.auth_env` | required with the section | The **name** of the environment variable that holds PHI's key (`A-Z 0-9 _`). A name this server uses for another secret is refused. |
| `phi.ca_file` | none (the system's roots) | PEM file of the CA that vouches for PHI; it replaces the system's roots for this connection. |
| `phi.timeout` | 10 | 0 (default) or 1..30 seconds for one request. |
| `phi.loopback_http` | `false` | Allows `http://` to a loopback IP address, for tests only. |
| `phi.tenants` | required with the section | `[{tenant, phi_tenant, sites}]`: under which name PHI knows a tenant, and at which of PHI's sites it may print (L4). Each tenant once, and one the connections name; `phi_tenant` is 1..128 printable ASCII characters without a space. `sites` are PHI's names of them, at most 100, each once; without any the tenant designs labels and prints none from here. A tenant that is not listed has no labels. |

## Secrets

Nothing secret is in the file, in an error, a log line or a response (`TestSessionOverTLSWithRealTokens` runs a whole session with a known token, subject,
tenant, cursor key, connection-string password and object store keys and looks for each in every line; every start refusal is tested the same way).

| Secret | How it is provisioned | Rules checked at start |
|---|---|---|
| Store connection string | environment `REPORTING_STORE_DSN` (the unit's `EnvironmentFile=`, mode 0600) | `sslmode=verify-full`, not a fixture database, the `production` profile row, the ledger at the binary's version, the connected role is the application role (`OpenProduction`). |
| Object store keys | environment `REPORTING_OBJECT_STORE_ACCESS_KEY`, `REPORTING_OBJECT_STORE_SECRET_KEY`, required when `object_store` is configured | Both set; `HEAD bucket` answers 200 (`the object store's bucket "NAME" is not usable: HEAD bucket answered status N`). |
| Cursor keys | files named by `cursor_key_files` | Regular file, **not a symbolic link**, owned by the user the server runs as, mode **0600 or 0400**, at most 4 KiB. Generate with `openssl rand -hex 32`. |
| TLS private key | file named by `tls_key_file` | The same rules as a cursor key; the certificate file must not be writable by group or others. |
| Issuer JWKS and bindings | files named by `jwks_file`, `bindings_file` (public data, personal identifiers) | Regular file, not a symbolic link, owned by the server's user or root, not writable by group or others. |
| Sign-in client secret | environment `REPORTING_SIGN_IN_CLIENT_SECRET`, only for a confidential client; absent for a public client (the recommended registration, PKCE alone) | 1..512 printable ASCII characters without a space; sent as HTTP Basic (`client_secret_basic`) to the token endpoint only. |
| Source credential (S19-A) | environment variable named by a connection's `options.auth_env` (one per product, e.g. `REPORTING_SOURCE_ERP_AUTH`), or, for a client of the product's authorization server, by `options.client_secret_env` (S27-A); and/or the client key file `options.client_key_file` | Set and 1..4096 printable characters without a space; sent only as `Authorization: Bearer` to that connection's `base_url`, a client's secret only as HTTP Basic to its `token_url`. The key file: regular, not a link, mode 0600 or 0400, at most 64 KiB. |
| Database account's password (S31-A) | environment variable named by a direct connection's `options.auth_env` (one per connection) | Set; sent only to that connection's database, over TLS or to a loopback address. Rotating it is a restart, rolled. The key of an API (S31-E) is the same variable: printable ASCII, sent in one header to that connection's `base_url` alone. |
| Webhook signing secret (S16-A) | environment `REPORTING_WEBHOOK_SECRET`, required when `schedules.webhook.url` is configured | 32..1024 bytes (generate with `openssl rand -hex 32`); give the receiver the same value. Never shown; rotating it is a restart, rolled, with the receiver accepting both for the while. |
| Signing secret of a tenant's webhook (S16-C) | environment variable named by the `secret_env` of its entry in `schedules.webhook.tenants` (`REPORTING_WEBHOOK_SECRET_…`), required with the entry | As above, and different from the deployment's and from every other tenant's: the server refuses to start with two that are equal, since one receiver could then sign as another's. |
| PHI's key (L2) | environment variable named by `phi.auth_env` | Set; 1..1024 printable ASCII characters without a space; sent as `X-API-Key` to `phi.url` alone. Rotating it is a restart, rolled. |
| SMTP password (S16-B) | environment `REPORTING_SMTP_PASSWORD`, required when `schedules.email.username` is set, refused when it is not | 1..1024 bytes without control characters; sent as SASL PLAIN only over TLS or to a loopback IP address, to `schedules.email.host` alone. Never shown; rotating it is a restart, rolled. |

A symbolic link is refused for the file itself (it is opened with `O_NOFOLLOW`); a link in a directory above it is the operator's layout and is not checked.

## Connecting a source product over HTTP (S19-A)

A connection with `"adapter": "http"` reaches a product that implements the reporting source protocol (docs/SOURCE_HTTP_PROTOCOL.md). Its `options`, read
strictly (an unknown field, `null` or a repeated key refuses the start; the error names the field, never the value):

| Option | Default | Rules |
|---|---|---|
| `base_url` | required | `https://host[:port][/path]`, no user, query or fragment, a clean path; `http://` only to a loopback IP address with `loopback_http`. |
| `loopback_http` | `false` | Allows `http://` to a loopback IP address, for qualification only. |
| `timeout` | 10 | 0 (default) or 1..60 seconds for one request, connection to the last byte. |
| `ca_file` | none (the system's roots) | Absolute path of a PEM file of the CA that vouches for the product; it **replaces** the system's roots for this connection (a pin). |
| `client_cert_file`, `client_key_file` | none | Both or neither: the platform's client certificate for mTLS and its key (mode 0600 or 0400). |
| `auth_env` | none | The **name** of the environment variable that holds the bearer credential (`A-Z 0-9 _`); the variable must be set. |
| `token_url`, `client_id`, `client_secret_env` | none | All three or none, and not with `auth_env`: the platform obtains its bearer from the product's authorization server by the OAuth 2.0 client credentials grant (ADR 0029, S27-A). The token endpoint (the same rules as `base_url`), the platform's client id there (1..256 printable characters without a space), and the **name** of the environment variable that holds the client's secret, sent as HTTP Basic (`client_secret_basic`) to the token endpoint only. |
| `token_scope`, `token_audience` | none | With `token_url`: the scopes to ask for, separated by single spaces, and the `audience` parameter some servers need. At most 1024 characters each. |
| `token_ca_file` | none (the system's roots) | With `token_url`: as `ca_file`, for the token endpoint's certificate. `ca_file` stays the product's. |
| `max_response_bytes` | 1048576 | 0 (default) or 4096..1048576. |
| `issuance` | `none` | `none` (issuing through the connection is unsupported), `rows` (the document authority of ADR 0003, one row per document) or `groups` (contract version 2, a row group per document, S03-K). |
| `companies` | `false` | `true` declares that the product implements the company directory of ADR 0015 (`POST /reporting-source/v1/companies`, protocol revision 1.1, S19-B): the platform then asks it for `GET /companies` and the console can offer a picker. Without it the route is never asked and the platform answers `supported: false`. Declare it only after `reporting-source-check -companies` passes. |
| `cancellation` | `false` | `true` declares that the product can be asked to cancel a document it issued (ADR 0025, `POST /reporting-source/v1/issue-cancellations`, S24-A): the platform then asks it for `POST /issues/{id}/cancellation`, and `GET /capabilities` says `issue_cancellation: true` for the product. It needs `issuance` `rows` or `groups` (a source cancels the documents it issues; with `none` the start is refused). Without it the route is never asked, the platform answers 422 `UNSUPPORTED_COMBINATION` and documents are cancelled in the product, as before, with the platform's register not knowing. Declare it only after `reporting-source-check -issue -cancellation` passes, never against production (it confirms and cancels one document). |
| `kept_results` | `false` | `true` declares that the platform keeps what it makes from this product's reads after the reads have expired, as far as the product vouches (ADR 0026, S25-B2): a read may then carry `scope_expires_at`, until when the product goes on answering whether the person's current rights still cover it, and an export file and a scheduled run's rows are kept for `retention.results` and an issued document's file for `retention.issued` after the read, never beyond that time; every download still asks the product. Without it nothing made from the connection's reads outlives them, as before, and a read that vouches for a scope beyond its own expiry is **refused** (`INTEGRITY_FAILURE`): the operator declares first and the product vouches afterwards. With it, a product that vouches for nothing is served as before. It is the operator's decision that this product's data stays on the platform for days and years: choose the deployment's two retention times and `quotas.stored_results` with it (each is one value for every connection), and count the kept files into the store's size and its backups. The order in which the option and the product's vouching are turned on, and off, is below ("Keeping results: the order"). The option is not the migration step of the same name (`015_kept_results`, docs/OPERATIONS.md): the step makes the store ready, the option says that this connection uses it. |

A connection needs a credential: a bearer (`auth_env`, or `token_url` and its client), a client certificate, or both (`loopback_http` alone is accepted for tests).
With `token_url` the token is kept in memory only and renewed before it expires (docs/SOURCE_HTTP_PROTOCOL.md section 1). Each server holds its own token for each connection. A
server starts without asking for one, as it starts without asking the product; a token that cannot be obtained makes the product unavailable (503), and waiting for one is
part of the request's `timeout`. The authorization server must answer `expires_in`, at most a day. The adapter follows no redirect,
uses TLS 1.2 or later and no proxy from the environment, and verifies every answer before it is used (an answer that does not verify is
`INTEGRITY_FAILURE`, a product that cannot be reached, is too slow or answers 5xx is `AUTHORITY_UNAVAILABLE`, 503 to the caller). Each request carries a
random `X-Request-Id` and the request's `traceparent`; the product logs them. **Before** a connection is added the product passes `reporting-source-check`
(docs/SOURCE_HTTP_PROTOCOL.md section 7) against the endpoint the platform will use, with the credential and CA the connection will use, and with
`-companies` when the connection will declare `companies`, with `-kept-results` when it will declare `kept_results` and, against the product's
test system, `-issue -cancellation` when it will declare `cancellation`. Rotating the credential
is a restart, rolled one server at a time, with the product accepting the old and the new credential for the while; a client's secret is rotated the same way, with the
authorization server accepting both. Its access tokens renew themselves.

**Keeping results: the order** (S25-B2, ADR 0026). A connection's options are read when a server starts, so declaring `kept_results` or dropping it is a
restart, rolled one server at a time, and the declaration holds once every server has it. The platform refuses a read that vouches for a scope through a
connection that does not declare (409 `INTEGRITY_FAILURE`, previews included), so the two sides are turned on in this order:

1. Every server runs a binary that knows the option (S25-B2 or later; docs/OPERATIONS.md "Workers and issue jobs").
2. The product vouches on its **test system**, passes `reporting-source-check -kept-results` there, and shows by its own test that it goes on authorizing
   a read after the read has expired (docs/REAL_SOURCE_ONBOARDING.md). The endpoint the platform uses does not vouch yet.
3. The operator declares `kept_results: true` on the connection and rolls the servers. Nothing changes: a product that vouches for nothing is served as
   before.
4. The product starts to vouch on the endpoint the platform uses. From its next read on, exports, scheduled runs and issued documents are kept.
   `reporting-source-check -kept-results` can be run against that endpoint now; it only reads.

A new connection is added with the option in one step, after the check has passed against the endpoint it will use. Turning it off is the reverse: the
product stops vouching for new reads and goes on answering for the reads it vouched for, each until its scope ends; then the operator drops the option
and rolls the servers. Dropping the option deletes nothing: what is kept stays until its own time and is authorized by the product at every download.
Out of order, either way, the reads that vouch are refused by the servers that do not declare until the order is restored; nothing is kept that was not
declared. What is kept is deleted before its time by `reporting-migrate erase` (docs/OPERATIONS.md "Erasing before the time"); a product that revokes a person's
rights stops that person's downloads at once.

## Reading a database directly (S31-A, S31-B, S31-D), an API (S31-E), or tables that people keep (S31-F)

A connection with `"adapter": "direct"` is for a system nobody can change: the platform reads its database itself (docs/ADR_0032_DIRECT_SOURCES.md). Two things are
the operator's, each in a reviewed file: the connection, and which companies each person may read. The datasets are made in the platform by the people the bindings name
`modeler`, or are the operator's too, in a file.

**Who answers for the rights.** With the protocol the platform asks the product, at every page and every download, whether this person may see these rows. Here
there is nobody to ask: **the bindings decide, and whoever maintains them answers for it.** When a person changes branch in the business system, the platform goes on
by its bindings until they are changed and reloaded. A system that can implement the protocol should.

The connection:

```json
{ "tenant": "acme", "integration": "wms", "source_tenant": "acme-prod", "adapter": "direct",
  "options": {
    "engine": "postgresql", "host": "wms-replica.internal", "port": 5432, "database": "wms",
    "user": "reporting_reader", "auth_env": "REPORTING_SOURCE_WMS_PASSWORD",
    "schemas": ["reporting"],
    "datasets_file": "/etc/reporting/wms-datasets.json",
    "companies": { "relation": { "schema": "reporting", "name": "warehouses" }, "id": "code", "name": "title" }
  } }
```

| Option | Default | Rules |
|---|---|---|
| `engine` | required | `postgresql` or `mysql` (MySQL 8.0 or later; MariaDB is not supported); `api` has options of its own, below. |
| `host`, `port`, `database`, `user` | required | A host name or an IP address; no connection string, no socket. |
| `auth_env` | required | The **name** of the environment variable that holds the password (`A-Z 0-9 _`); the variable must be set. |
| `ca_file` | none (the system's roots) | Absolute path of a PEM file of the CA that vouches for the database; it **replaces** the system's roots. TLS 1.2 or later is required and the name is verified; there is no option to skip it. |
| `loopback_plaintext` | `false` | Allows a database on a loopback IP address without TLS: a test, or a proxy on the same host. |
| `schemas` | none | At most 32. The schemas whose tables and views a dataset may be made over; with MySQL, its databases, written as the server writes them. |
| `queries` | none | At most 100, by name, 16 KiB each: the operator's own `SELECT`, for a source in which no view can be created. It is reviewed as this file is. At least one of `schemas` and `queries` is needed. |
| `statement_timeout` | 10 | 0 (default) or 1..18 seconds for one statement. |
| `max_statements` | 4 | 0 (default) or 1..32 statements at once, for each server. Several servers add up. |
| `datasets_file` | none | Without it the datasets are made in the platform, below. With it they are this file's and no other: an absolute path, at most 1 MiB, writable by its owner alone. |
| `companies` | none | Where the companies' names are: a relation and its columns `id` and `name`. Without it a company is offered by its id. |

**The account** can read what the datasets need and write nothing. Make a role of its own:

```sql
CREATE ROLE reporting_reader LOGIN PASSWORD '…';
GRANT CONNECT ON DATABASE wms TO reporting_reader;
GRANT USAGE ON SCHEMA reporting TO reporting_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA reporting TO reporting_reader;
```

With MySQL:

```sql
CREATE USER 'reporting_reader'@'10.0.0.%' IDENTIFIED BY '…' REQUIRE SSL;
GRANT SELECT ON reporting.* TO 'reporting_reader'@'10.0.0.%';
```

The start is refused when a PostgreSQL account is a superuser, makes roles or databases, replicates, is a member of a role that writes, or can write any table outside the system
schemas, and says which. A right to create objects in `public` (the default before PostgreSQL 15) is not refused; revoke it all the same. A MySQL account, with
all of its roles, may have `SELECT`, `SHOW VIEW` and `SHOW DATABASES` and nothing else: `EXECUTE` is refused as well, because a procedure writes with the rights of who made it, and views do not need it
unless they are `SQL SECURITY INVOKER`. Give the platform a schema of
views made for reporting rather than the system's own tables: a view keeps its columns when the system changes underneath, and a join or a formula belongs in it.
**Point the connection at a replica** when there is one. A report is a statement on the business database: `max_statements` and `statement_timeout` bound what
the platform asks of it, and an index on the scope column and on the business date is what makes it fast.

**What differs with MySQL** (S31-D, docs/S31D_SCOPE.md). `BOOLEAN` is `tinyint(1)` there, so such a column is a yes or no and any value but 0 and 1 fails the read; a code kept in a
`tinyint(1)` needs a view with `code + 0`. In one of the `queries` the server does not say that a number is a `tinyint(1)`: it is an integer. Texts are the same when they are written the same, whatever
the collation takes for equal. A read during which MySQL made a value up with a warning (a text that is no number taken for 0, a `GROUP_CONCAT` cut at its limit) fails with `STATEMENT_FAILED`; a division by 0 is
no value, as MySQL has it. The times of a table without a zone need no time zone tables in the server. A MyISAM table has no transactions: a read of one can see a change that is being made.

**The datasets, made in the platform** (S31-B, docs/S31B_SCOPE.md). Give the role `modeler` to at least two people in the bindings: one saves a version, another publishes it.

```json
[ { "subject": "m1", "client_id": "console", "tenant": "acme", "integrations": ["wms"], "roles": ["viewer", "modeler"], "companies": { "wms": ["1000"] } },
  { "subject": "m2", "client_id": "console", "tenant": "acme", "integrations": ["wms"], "roles": ["viewer", "modeler"], "companies": { "wms": ["*"] } } ]
```

A modeler sees the names of every table, view and column the account may read in the allowed schemas, with the comments the database holds, and rows only of the companies
the binding gives them. What a dataset exposes is decided by the two of them together: every person bound to the product sees every published dataset of it. A version
that turns out wrong is withdrawn, by either, and nothing of it is run or opened from the next request on, until it is published again.

**Or in a file**, which only the operator changes, at a restart. The fields are the same in both places:

```json
{ "schema_version": "1.0", "datasets": [
  { "version": "1", "definition": {
    "id": "shipments", "name": "发货明细", "description": "每行一张已发出的运单",
    "relation": { "schema": "reporting", "name": "shipments" },
    "timezone": "Asia/Shanghai",
    "scope": "warehouse_code",
    "as_of": { "column": "shipped_at", "match": "on" },
    "columns": [
      { "id": "waybill", "label": "运单号", "role": "dimension", "type": "string", "source": "waybill_no" },
      { "id": "shipped_at", "label": "发货时间", "role": "dimension", "type": "datetime", "source": "shipped_at", "cut_fraction": true },
      { "id": "weight", "label": "重量", "role": "metric", "type": "decimal", "scale": 3, "unit": "kg", "source": "weight_kg", "nullable": true, "aggregation": "sum" }
    ],
    "filters": [ { "field": "waybill", "operators": ["eq", "in", "prefix"] } ],
    "sorts": [ { "field": "shipped_at", "directions": ["asc", "desc"] } ]
  } } ] }
```

| Field | Meaning |
|---|---|
| `relation` | `schema` and `name`, or `query`: the name of one of the options' `queries`. |
| `scope` | The source's column that says whose a row is (company, warehouse, branch, customer). Without it, and for rows in which it is empty, only who may read everything (`["*"]`) sees the rows. |
| `as_of` | The column of the business date, and whether a report for a day has the rows `on` it or `up_to` it. Without it the dataset can be asked for today only. A column of a time without a zone needs `clock`: `local` (the clock of `timezone`) or `utc`. |
| `columns` | Dimensions first. `type`: `string`, `integer`, `decimal` (with `scale`), `date`, `datetime`, `boolean`. `nullable`: the value may be absent. `aggregation: "sum"`: the platform may add the values up; leave it out for a price, a rate or a balance that must not be. |
| `grouped` | The dimensions are the groups, and every metric has `fold`: `sum` or `count`. |
| `max_rows` | How many rows one read may have when that is more than 1000 (S29-C): 1001..100000, and rows times columns at most 2,000,000. The statement still has to end within `statement_timeout`, and the server holds the rows in memory while it makes the read: leave it out unless a detail report needs it. A result of more than 1000 rows is shown page by page and downloads as a workbook; it makes no PDF, dashboard or document. |
| `cut_fraction` | Show and compare a time to its whole second. Without it a time with a fraction fails the read. |
| `filters`, `sorts` | What a reader may narrow and order by (docs/ADR_0023_PUBLISHED_FILTERS_AND_SORTS.md). |

Change a dataset by adding a version and leaving the old one: a report names the version it was made on. In the file, results made from a version whose definition was changed
in place are no longer shown to anyone; it is read at the start, and a change is a restart, rolled. In the platform a saved version is never changed.

**The companies of each person** are in the bindings file, for each directly read product of the binding, and take effect with a reload:

```json
[ { "subject": "u1", "client_id": "console", "tenant": "acme", "integrations": ["wms"], "companies": { "wms": ["1000", "1100"] } },
  { "subject": "u2", "client_id": "console", "tenant": "acme", "integrations": ["wms"], "companies": { "wms": ["*"] } } ]
```

`["*"]` is every row, those of no company included. A directly read product without an entry is refused, and so is an entry for any other product, because it would decide
nothing: the `http` product decides itself. A person sees every dataset of a product they are bound to; data for fewer people goes in another connection. When a person has
several bindings, they read what all of them allow.

**In order:** write the files; `check-config` (offline); `check-connections`, which prints whether each account only reads, what came of each request of an API, and what is wrong with each dataset of a file (`COLUMN_MISSING`,
`SOURCE_TYPE_DOES_NOT_FIT`, …) or that it fits (the platform's own datasets are checked when they are published); restart, rolled; add the product to the bindings; reload. Compare a total with the system's own before anyone relies on it.

**When a read fails** the person sees 409 or 503 and the log has `direct_read_failed` with the integration, the dataset, its version, a code and the column:

| Code | What happened |
|---|---|
| `RELATION_NOT_READABLE`, `COLUMN_MISSING`, `SOURCE_TYPE_DOES_NOT_FIT` | The source changed: a relation gone or no longer granted, a column gone, another type. Publish a version that fits, or put the view back. |
| `VALUE_MISSING`, `VALUE_DOES_NOT_FIT` | A row has no value where the definition says there is one, or a value the declared type or scale cannot hold. The definition or the data is wrong; nothing is rounded. |
| `TOO_MANY_ROWS` | More than 1000 rows or 1 MiB, or for a dataset with `max_rows` more than that or 64 MiB. The person must narrow the query (`BUDGET_EXCEEDED`). |
| `LARGE_READS_BUSY` | Two reads of datasets with `max_rows` were being made on this server for the connection, and neither ended within five seconds (503). If it is frequent, narrow the reports or add a server. |
| `STATEMENT_TIMED_OUT`, `SOURCE_UNAVAILABLE` | The statement ran out of its time, or the database did not answer. |
| `KEY_REFUSED` | The API answered 401 or 403: the key is wrong, has expired or may not read this. |
| `REQUEST_TAKES_ANOTHER_DATE` | The dataset's business date is not the one its request is asked for: the configuration changed after the dataset was published. |
| `ACCOUNT_CAN_WRITE` | The account was given a right to write. Nothing is read until it is taken away; it is asked again at the next read. |
| `STATEMENT_FAILED`, `ROW_OUTSIDE_QUERY` | The database refused the statement (a named query that divides by zero, for example), or answered a row that was not asked for. |

### An API instead of a database (S31-E)

For a system that has an HTTP API and no database account to give. The operator writes one request for each kind of row; a dataset is then made over it as over a view, by its name (`"relation": {"query": "receipts"}`). Everything
else of this chapter holds: the datasets, the companies, the 15 minutes, 1000 rows.

```json
{ "tenant": "acme", "integration": "erp", "source_tenant": "acme-prod", "adapter": "direct",
  "options": {
    "engine": "api", "base_url": "https://erp.example.com/api/v2/", "auth": "bearer", "auth_env": "REPORTING_SOURCE_ERP_KEY",
    "requests": {
      "receipts": {
        "comment": "收货明细，每行一次收货",
        "path": "receipts?status=posted&size=5000",
        "as_of": { "column": "booked_on", "date": "bizDate", "match": "on" },
        "companies": { "column": "site", "parameter": "sites", "join": "," },
        "rows": "data.items", "whole": { "count": "data.total" },
        "columns": [
          { "name": "site", "type": "string", "comment": "仓库代码" },
          { "name": "booked_on", "type": "date", "comment": "入账日期" },
          { "name": "item", "path": "item.name", "type": "string", "comment": "货品" },
          { "name": "qty", "type": "decimal", "nullable": true, "comment": "数量" } ] } }
  } }
```

| Option | Default | Rules |
|---|---|---|
| `base_url` | required | `https`, ending with a slash. `loopback_plaintext` allows `http` to a loopback IP address; `ca_file` as for a database. |
| `auth`, `auth_env`, `auth_header` | `auth` required | `bearer`; `basic`, whose variable holds `name:password`; `header`, with the header's name in `auth_header`; or `none`. The key is in the variable that `auth_env` names. |
| `requests` | required | 1..100, by name. |
| `statement_timeout`, `max_statements` | 10, 4 | For one request, and for requests at once, for each server. |
| `datasets_file`, `companies` | none | As for a database. `companies.relation` is `{"query": "the name of a request"}`, one that takes no business date. |

| Of a request | Rules |
|---|---|
| `path` | Under `base_url`, with the fixed part of the query string. **Write the API's own defaults out here**: a page size, a period, a status. What it leaves out on its own, the platform cannot know. |
| `method`, `body` | `GET`, or `POST` with a fixed JSON object, at most 16 KiB, for an API that is asked by POST. It must be a request that only reads. |
| `rows` | Where the list of rows is in the answer, names joined by dots; empty when the answer is the list. A name that has a dot itself cannot be reached. |
| `whole` | How it is known that no row was left out, one of: `count`, where the answer says how many there are; `more`, where it says whether or where there are more (`false`, `null`, `""` and `0` are none, and the place must be there); `"always": true`, the operator's own word that the API never cuts an answer short. |
| `columns` | 1..256: `name`, `path` in the row when it is another, `type`, `nullable` when the value may be null or missing, `comment` (its first words become the title). `type`: `string`, `integer`, `decimal`, `boolean`, `date` (`YYYY-MM-DD`), `instant` (RFC 3339 with its offset), `epoch_seconds`, `epoch_milliseconds`, `time` (without an offset). |
| `as_of` | How it is asked for the business date. A column of dates: `date`, the parameter, and `match`, whether the API answers the rows `on` the day or `up_to` it. A column of times: `from` and `to`, the first instant wanted and the first no longer wanted, or one of them. A dataset over the request has its business date in this column. |
| `companies` | How it is asked for companies: the `column`, the `parameter`, and `join` when all go into one value; else the parameter is repeated, and in a body it is a list. For a person who reads everything it is not sent, and the API must then answer every company's rows. |

`as_of` and `companies` make the answers smaller. They do not decide who sees what: the platform goes over the rows that came back and keeps the day's and the person's. Leave them out when the API has no such parameter and its answers are small. No value of the
options may be `null`.

**What the platform cannot check.** A database is asked what the account may do; an API cannot be. Get a key that only reads. The platform sends the configured requests and no other, follows no redirect and uses no proxy of the environment.

**Before it is relied on**, run `check-connections`. It sends every request once, for today (UTC) and for every company, and prints how many rows came back as declared, or the code and the column. An answer is at most 8 MiB, unpacked; `TOO_MANY_ROWS` also means that the answer
said itself that there is more. `STATEMENT_FAILED` is an answer that is not JSON of the declared form, `RELATION_NOT_READABLE` a request that the API does not know (400, 404, a redirect), `SOURCE_UNAVAILABLE` one that is down or has too much to do (429, 5xx).

### Tables that people keep in the platform (S31-F)

For data that no system holds: a budget, targets, a table that maps codes. The connection has no address and no secret:

```json
{ "tenant": "acme", "integration": "planning", "source_tenant": "acme-planning", "adapter": "direct",
  "options": { "engine": "files", "companies": { "relation": { "query": "warehouses" }, "id": "代码", "name": "名称" } } }
```

`companies` and `datasets_file` are the only other options, and both may be left out; without `companies` people type the ids. A relation is the id of a table: here `warehouses`, which somebody has to give and somebody else to confirm like any other. Until then
the names are missing and nothing else.

**Who does what is in the bindings.** People are bound to the product with `companies` as for a database. Giving a table, looking at its rows, confirming, emptying and deleting take the role `modeler` **and** `"planning": ["*"]`, because a table holds every company's rows. Name at least two such
people: who saved a version cannot confirm it. A modeler with a list of companies defines datasets over the tables and sees their own rows.

**The rows stay until somebody removes them**, in the platform's own database (docs/OPERATIONS.md "Tables that people keep"). Do not use such a table for what a connected system owns: that would be a second truth beside it, and the platform cannot tell. Every result says
手工录入 on the screen, in the PDF's footer and in the workbook. Bounds: 100 tables for each product, 500 versions of one, 10,000 rows, 200 columns and 4 MiB in a version; a pasted text at most 1 MiB.

## What a start does, in order

Each failure is a refusal whose text is fixed and names the step (`reporting-server: start refused at step "store": …`) and is logged as `start_refused` with the step only:
**configuration** (the file's own rules, including a ring of five, plain HTTP on a public address) → **secrets** (cursor keys, the connection string's presence, the object store keys, the
webhook's secret and the SMTP password when their sections ask for them, the TLS pair) → **issuer** (the access-token profile; then every product of every binding must be a connection of the binding's tenant, ADR 0016, and the companies must be named for the directly read ones and no other, S31-A) → **sign in** (the `sign_in` section with the client secret of the environment, the CA file read) → **adapters** (an unregistered or unknown adapter name, a factory that fails, a simulator without the allowance) → **store**
(`OpenProduction`; its own refusals keep their text, any other error, a connection failure, is reduced to a fixed text because it may name the host or the user) → **adapters** again (S31-A: a directly read database whose account can write; one that does not answer is logged and does not stop the start) → **object store**
(`HEAD bucket`) → **pdf**, **private directories** → **service** → workers and sweep → **listen** (`the listen address cannot be bound`). A refused start releases everything it
opened and stops the workers it started. The start line (`start`) carries the binary's version, the ledger's version, the number of cursor keys, the connections and workers, the trusted `kid`s,
and whether TLS, an object store, PDF, issuance, embedding, the browser sign-in (`sign_in`), the scheduled reports (`schedules`) and their deliverers (`webhook`, with `webhook_tenants`, the number of tenants with an endpoint of their own, and `email`) and PHI (`phi`) are on, and (ADR 0016) `connections_sha256`, `bindings` and `bindings_sha256`: the digests of
what is in force, the same that `check-config` prints, so that a reviewed file can be matched to a running server.

**Adding a product** (ADR 0016): add the connection to the configuration file and restart (rolled), then add the product to the bindings and reload. A
binding that names a product no connection of its tenant serves is refused, at start and in `check-config` with the number of such products, at reload with
`ISSUER_BINDING_UNSERVED`. `GET /session` lists only the products the server serves. Removing a product goes the other way: the bindings first, then the
connection.

## Labels and PHI (L2, L4)

Labels are designed and kept here and printed by PHI (ADR 0035, ADR 0038). With every print PHI is handed the label and its values; it keeps no label. While this platform is down
none of its labels is printed.

```json
"phi": {
  "url": "https://phi.internal:8443",
  "auth_env": "REPORTING_PHI_KEY",
  "ca_file": "/etc/reporting/tls/phi-ca.pem",
  "tenants": [ { "tenant": "acme", "phi_tenant": "acme-dc", "sites": ["dc-1", "dc-2"] } ]
}
```

**In order:** have PHI's operator give you a key that may print, PHI's name of each tenant and of its sites; add the section and the variable; `check-config`; `check-connections`, which asks PHI
as each tenant what it prints and says `answers, and prints N kinds of bar code; M printers at its sites` or a code (`PHI_UNAVAILABLE`, `PHI_DENIED`, `PHI_ANSWER`, `PHI_INCOMPATIBLE`:
another version of PHI's label format); restart, rolled. A person needs `designer` to save a label and `publisher` to publish or withdraw one; one person may have
both. Everybody of the tenant may print what is published.

- **PHI is asked as `idp-reporting` and with no role**: a gateway in front of PHI need not give it any. Who published or printed a label is in this platform's audit, not in PHI's; the audit's event of a print names PHI's job. The
  key prints at every site of every tenant PHI lets it into: `sites` is this platform's rule and not PHI's.
- **A system prints with an identity of its own**, bound as a person's is (docs/ACCESS_JWT.md), through `POST /labels/{id}/prints`.
- **PHI need not be up for this server to start or to be ready.** While it is away nothing can be previewed, published or
  printed, and nothing is kept to be printed later.
- No proxy from the environment is used and no redirect followed.
- **Changing `phi_tenant`, the address or the sites** needs nothing else: the labels are here. **Taking the section out** leaves them here too, and nobody prints them.

## Browser sign-in (S15-A)

With a `sign_in` section the console offers 「使用企业账号登录」: OpenID Connect's authorization code flow with PKCE (S256), the code exchanged by the
server (ADR 0019, docs/S15A_SCOPE.md). The console reads `GET /api/reporting/v1/sign-in` (unauthenticated, `no-store`, nothing secret; `{"enabled": false}` without the section), sends the browser
to `authorization_endpoint` with `response_type=code`, `client_id`, `redirect_uri`, `scope`, a random `state` and `nonce`, and `code_challenge` with
`code_challenge_method=S256`; the provider sends it back to `redirect_uri` (the console's page) with `code` and `state`; the console checks `state`, removes
the code from the address, and posts `{code, code_verifier, nonce}` to `POST /api/reporting/v1/sign-in/token`. The server sends `grant_type=authorization_code`,
the code, the verifier and the configured `redirect_uri` (and `client_id` for a public client) to `token_endpoint` over HTTPS, and answers the access token
only when its own verifier (`issuer`, docs/ACCESS_JWT.md) accepts it. From then on the token is used exactly like a pasted one.

**Registering the client at the provider** (to be done with the real IdP, go-live item 16):

- Client type: **public** (no secret; PKCE is the proof) is the recommended registration. A provider that insists on a confidential client gets its secret in
  `REPORTING_SIGN_IN_CLIENT_SECRET`, sent as `client_secret_basic`; `private_key_jwt` and mTLS client authentication are not supported.
- Grant: authorization code only; PKCE **required**, method `S256` only (no `plain`); no implicit or hybrid flow; refresh tokens are not used (the server drops one if the provider returns it).
- Redirect URI: exactly `sign_in.redirect_uri`, `https://<the console's host>/console/`, registered as an exact string (no wildcard, no prefix match).
- Access token: a JWT the platform's `issuer` section accepts: `iss`, `aud` (= `issuer.audience`), `scope` with `issuer.required_scope`, a lifetime within `max_token_lifetime`, signed by a key of `jwks_file`,
  and a `sub` and client that a binding lists. A provider that issues opaque access tokens cannot be used as is (`SIGN_IN_TOKEN_REFUSED`).
- Allowed origins / CORS: none needed: the browser never calls the token endpoint.

**Ory Hydra** (ADR 0040; tried with v26.2.0). Set `issuer.token_profile` to `hydra`. Then:

- Hydra signs JWT access tokens only with `strategies.access_token: jwt`. `strategies.jwt.scope_claim` may stay as it is.
- The client: `token_endpoint_auth_method` `none`, `grant_types` `authorization_code`, `response_types` `code`, `scope` with `openid` and `issuer.required_scope`, and `audience` with
  `issuer.audience`. The console asks for that audience by name; the login page has to grant the audience that was asked for. If it grants one of its own instead, the sign-in ends with
  `SIGN_IN_TOKEN_REFUSED`. The audience is one word without a space and is not the client's id.
- The lifetime: give this client an hour (`authorization_code_grant_access_token_lifespan: 1h`) and set `issuer.max_token_lifetime` to 3600. With Hydra's usual ten minutes people would sign
  in again every ten minutes, because the console keeps no refresh token.
- `issuer.issuer` is, to the letter, the `issuer` of `/.well-known/openid-configuration`, with or without a slash at the end as it stands there.
- `jwks_file`: of the keys at `/.well-known/jwks.json` only the one that signs access tokens (the `kid` in the header of an access token). The other one signs ID tokens.
- In the bindings `subject` is the `sub` of the person's access token and `client_id` is this client. Roles, a tenant and permissions in the token are not read.

The exchange is bounded: at most 16 at once in a process (beyond it `503 SIGN_IN_BUSY`), `timeout` seconds each, an answer of at most 64 KiB, no redirect
followed. A code is redeemed once per process (`409 SIGN_IN_REPLAYED`); behind a balancer, a code replayed to another server is refused by the provider,
which must refuse a second redemption (RFC 6749 §4.1.2). The routes are unauthenticated: rate-limit `POST /api/reporting/v1/sign-in/token` at the
balancer like any login endpoint. The paste form stays hidden unless `paste_fallback` is `true`.

## Health and readiness, and the load balancer

- `GET /healthz` → `200 {"status":"ok"}`. No authentication, no dependency touched; it stays 200 for as long as the process answers (a drain closes the listener, so a new connection is refused).
- `GET /readyz` → `200 {"status":"ready"}` only if the store answers, its ledger is at the binary's version and the profile row is `production`, the connected role still satisfies the application role's rules
  (privileges and row-level security, so a grant or a `DISABLE ROW LEVEL SECURITY` made under a running server is seen), the object store answered its last check (cached for 10 seconds, so a probe is not a request
  to the bucket) and the server is not draining. Otherwise `503 {"status":"not_ready","reason":"store"|"schema"|"roles"|"object_store"|"draining"}` and nothing else. Concurrent probes share one check at a time, so a flood of probes is one query at a time, not a storm; the routes are unauthenticated and say, to anyone who can reach them, which dependency is down, so expose them to the balancer and the monitoring network and not to the internet.

Both answers carry the API's security headers and `Cache-Control: no-store`, and are mounted ahead of the console, so the console's static handler never serves them. **Point the balancer's
health check at `/readyz`** (take a server out of rotation when it is 503) and use `/healthz` only for "restart the process if it does not answer". `draining` is for the balancer to see during a
rolling stop: the first act of a drain is to turn readiness to 503; the listener closes right after, and the server waits for requests in flight and jobs in hand.

## Metrics

With `metrics_listen` set (for example `"127.0.0.1:9464"`), the server serves `GET /metrics` in the Prometheus text format on a second, plain-HTTP
listener; nothing else is on it, and nothing of it is on the API's listener. The address must be a loopback IP: the metrics carry no
authentication, so a scraper on another host reaches them through an agent or a local proxy on the same machine. Unset, there is no listener.

| Series | Kind | Labels |
|---|---|---|
| `reporting_http_requests_total` | counter | `route` (the mux pattern, as in the access log; `unmatched` for a 404), `status` (`2xx`..`5xx`) |
| `reporting_http_request_duration_seconds` | histogram | `route` |
| `reporting_jobs_run_total` | counter | none: jobs this process's workers claimed and ran to their end |
| `reporting_worker_failures_total` | counter | `code` (the platform's error code, as in `worker_failed`) |
| `reporting_sweeps_total`, `reporting_reloads_total` | counter | `outcome`: `ok` or the code of the failure or refusal |
| `reporting_schedule_passes_total` | counter | `outcome`: `ok` or the code of a failed pass of the scheduler (S16-A) |
| `reporting_deliveries_total` | counter | `outcome`: `delivered`, `rejected`, `redirected`, `throttled`, `server_error`, `unreachable` (one per attempt as a whole: with a webhook and an email both configured, the fan-out's result) |
| `reporting_http_in_flight`, `reporting_workers_busy`, `reporting_draining` | gauge | none |
| `reporting_ready` | gauge | `reason`: `none`, or the word `/readyz` would answer |
| `reporting_build_info` | gauge | `version` |

As in the log, no tenant, subject, client, integration, job id, path or query is ever a label: the series say how the server is doing, not
who uses it. Counters start at zero with the process. Alert on `reporting_ready == 0` (with its reason), a rising rate of
`reporting_worker_failures_total` or `5xx`, and `reporting_sweeps_total{outcome!="ok"}`.

## Logging

One JSON object per line on stderr (the journal): `ts`, `level`, `event` and counts and codes only. Events: `start`, `start_refused`, `reload` (outcome `ok` with the trusted `kid`s and the binding count, or `refused` with a code),
`sweep` (counts) and `sweep_failed` (a code), `direct_source` (S31-A, one per direct connection at the start: `outcome` `read_only`, `requests` with their number for an API, whose key nobody can ask what it may do, or `unchecked` when the database did not answer), `direct_read_failed` (the integration, the dataset and its version, a code and the column; never a value), `direct_reads_cleared` (a count) and `direct_reads_clear_failed` (a code), `schedule` (counts of runs started, advanced and whose lease was lost) and `schedule_failed` (a code), `delivery` (S16-A, S16-B: one line per deliverer and attempt: `deliverer` (`webhook` or `email`), its outcome word and status (an HTTP status, an SMTP reply code), for the webhook `endpoint` (S16-C: `tenant` for the tenant's own, `default` for the deployment's), the attempt's number, the delivery's state after the attempt as a whole and the run's and schedule's platform ids; never the endpoint, the secret, an address, a schedule's name or a mail's body), `sign_in` (one per code exchange, S15-A: `outcome` `ok` at info, else `replayed`, `busy`, `provider_refused`, `provider_client_refused`, `provider_status`, `timeout`, `unreachable`, `oversized`, `malformed` or `nonce_mismatch` at warn; never the code, the verifier, a token or the provider's text), `worker_failed` (a code: the platform's own, else `EXECUTION_FAILED`), `drain_begin`, `drain_end`, `http_server_error` (a panic in a handler or a failed handshake, with
neither the panic's value nor the client's address), and one `access` line per request: `method`, `route` (the mux pattern, e.g. `GET /api/reporting/v1/jobs/{id}`, `unmatched` for a 404), `status`, `duration_ms` and a random
`request_id` (also the `X-Request-Id` of the answer), and the request's `trace_id` and `span_id`. No query string, body, header, subject, tenant, path or error text is logged.

Tracing (S14-A, docs/S14A_SCOPE.md) follows W3C Trace Context. Every request, health and console included, gets a server span: when it carries exactly one `traceparent` header that parses
strictly (version `00` exactly 55 characters, lowercase hex, neither id all zero; a higher version read by the specification's rules; `ff` refused), the span continues that trace with a new
span id and the caller's sampled flag; otherwise it is the root of a new trace (random ids, sampled). The answer carries the server span as its own `traceparent` (`00-<trace_id>-<span_id>-<flags>`,
nothing else); `access` logs the same two ids. A `tracestate` header is ignored: not logged, not answered, not passed on. The trace id is the caller's when its header is valid, so it correlates and
proves nothing: `request_id` is always the server's own. The span is in the request's context, where a source adapter reads it (`tracecontext.FromContext`) and sends
`tracecontext.Traceparent(ctx)` to its source product. A job runs in a trace of its own, started when a worker claims it: `worker_failed` carries that `trace_id` and `span_id` (the admitting
request's trace is not stored with the job). No exporter or span store exists; the ids are for the log and the source products' logs.

## Reload (SIGHUP)

`kill -HUP` (or `systemctl reload`) re-reads `jwks_file` and `bindings_file` and calls `Verifier.Replace`: a valid change takes effect from the next authentication (a removed signing key is refused from then on, an added one
accepted; see docs/ACCESS_JWT.md for the two exposure windows); a failing one leaves the previous configuration in force and is logged by its code: `ISSUER_FILE_UNREADABLE` (missing, a symlink, not regular, too large, wrong
owner or mode), `ISSUER_FILE_INVALID` (the bindings file is not the strict list) or `ISSUER_CONFIG_REFUSED` (the access-token profile refused the whole configuration, which changes nothing), or `ISSUER_BINDING_UNSERVED` (a binding names a product that no connection of its
tenant serves; checked after the profile, ADR 0016), or `ISSUER_BINDING_COMPANIES` (a directly read product without its companies, or companies of another product, S31-A). A successful reload logs `bindings`, `bindings_sha256` and how many bindings it added, removed and changed (`bindings_added`,
`bindings_removed`, `bindings_changed`; a binding is its subject, client and tenant, a change is another list of products or of companies); never an identifier. **Nothing else is reloaded**:
the cursor ring, the quotas, the connections, TLS (certificate renewal is manual and needs a restart), the object store, the store's connection string and every other field need a restart, rolled one server at a time.
Install a changed issuer file by writing a new file and renaming it over the old one, so that a reload never reads half a file.

## Shutdown (SIGTERM, SIGINT)

`/readyz` turns 503 `draining` at once; the loops stop claiming; the listener closes (a new connection is refused); requests in flight finish and a job a worker already holds runs to its end, both within
`shutdown_grace`; then the pools and the object store's idle connections close and the process exits 0. If the grace runs out the remaining connections are closed, the store is left open under a worker
that is still inside a call, the log says how many jobs were left (`drain_end`, `jobs_left`) and the exit code is **2**: the job keeps its lease and another process claims it once the lease (30 seconds, the
database's clock) has run out. Set the unit's `TimeoutStopSec` above `shutdown_grace`.

## The sweep

The retention sweep (`retention.sweep_interval`) is **off by default and cannot work on a production store**: the server connects as the application role, which never deletes (S04-A), so the sweep is refused and logged as
`sweep_failed` with `AUTH_SCOPE_DENIED`. Run `reporting-migrate sweep` (docs/OPERATIONS.md "Retention") from a scheduler with the sweep role. The loop exists for a store whose role may sweep, and is tested with counts and codes.
The sweep also deletes the old runs of scheduled reports (S16-C): after 90 days, or what `--run-retention-days` says.

With an object store, a sweep reconciles the bucket (it lists every object, to find the ones no row names) only when the bucket is due, not every time (S25-B1): when no reconciliation began within the last 23 hours by
default, and at once after a sweep that left objects behind or did not complete. `reporting-migrate sweep --reconcile-every D` and `retention.reconcile_interval` set the interval, and the `sweeps` ledger is where every
process that sweeps reads whether the bucket is due (docs/OPERATIONS.md "The sweep and the reconciliation"). A scheduler may therefore run the sweep as often as it likes: the listing does not grow more frequent with it,
as long as the sweeps complete and leave nothing. Give the schedule a period longer than a sweep takes, the day's reconciliation included: a sweep that starts while another is still listing the bucket lists it too. What
no ledger row knows of waits for the next reconciliation, up to the interval: the file of a publication that failed after its file was put, and the files of a batch whose sweep was killed between its rows and its objects.

## A hardened systemd unit

```ini
# /etc/systemd/system/reporting-server.service
[Unit]
Description=Reporting platform server
After=network-online.target
Wants=network-online.target

[Service]
User=reporting
Group=reporting
EnvironmentFile=/etc/reporting/server.env            # REPORTING_STORE_DSN=…, REPORTING_OBJECT_STORE_ACCESS_KEY=…, …  (mode 0600, owner reporting)
ExecStart=/usr/local/bin/reporting-server run -config /etc/reporting/server.json
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=2
TimeoutStopSec=45                                    # above shutdown_grace (30)
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=true          # not with a pdf section: the Typst sandbox needs user namespaces
LockPersonality=true
MemoryDenyWriteExecute=true
CapabilityBoundingSet=
AmbientCapabilities=CAP_NET_BIND_SERVICE             # only if listen is below 1024
SystemCallFilter=@system-service
UMask=0077
# Private directories (layout_directory, …) live under StateDirectory= and must be mode 0700:
StateDirectory=reporting
StateDirectoryMode=0700

[Install]
WantedBy=multi-user.target
```

`Restart=on-failure` restarts after exit codes 1 and 2 and after a crash, not after a clean stop. The unit is an example: it is not tested here (no systemd in the qualification), only the properties it relies on are
(exit codes, SIGHUP, SIGTERM, file modes).

## Several servers (S11-B)

With `"design_store": "database"` the designs live in the store, so any number of servers on the same database serve the same layouts, dashboards,
templates, backgrounds and images; a change of one owner's designs is one transaction that locks that owner's row, so two servers never interleave
their changes. Jobs, snapshots, artifacts and issue records were already shared (the store, the object store). What stays per process: the
requests-in-flight cap (`max_in_flight`) and the queries-in-flight quota (docs/API.md "Limits"). The start line says `design_store`.

Moving an existing deployment from the directories to the database: stop the servers, run `reporting-migrate import-designs` (docs/OPERATIONS.md
"Designs in the store"), then switch `design_store` and start them.

## Upgrade procedure

1. Build or install the new binary beside the old one. Run `reporting-server check-config -config …` with it (offline).
2. `reporting-migrate status`, then `reporting-migrate up` as the migrator role, then `reporting-migrate roles …` if a step created a table (011 `designs`, 012 `audit_events`, 013 `schedules` and `schedule_runs`, 014 `issue_cancellations`, 017 `reports` with its versions and releases, 018 `direct_reads`, 019 `datasets` and 020 `files` with their versions and releases, 021 `asset_parts`, 025 `labels`, 026 `label_images` and 029 `fills` do, whether or not the deployment uses them: without `roles` the server refuses to start at step store, "no INSERT … on designs", "on audit_events", "on schedules" or "on issue_cancellations") (docs/OPERATIONS.md "Schema lifecycle").
   The ledger check goes both ways: an **older binary refuses to start against a newer ledger, and a running older server turns `/readyz` 503 `schema`** the moment `up` has been applied. That is the check doing its work, so
   roll the servers right after the migration; a migration is not a thing to apply and then leave for a day.
   The step `run_retention` (027, S16-C) creates no table, but the sweep role needs two rights more: run `roles` with `--sweep-role` again, or the next sweep is refused with what it lacks.
   The step `issue_batches` (022, S24-B) creates no table and needs no `roles`; it holds `jobs` for one pass over the table (docs/OPERATIONS.md "Batches of issues").
   The step `report_prints` (023, S32-A) creates no table and needs no `roles`; it checks the rows of `audit_events` once, under the table's exclusive lock.
   The step `erasures` (024, S33-A) creates a table the server never writes: the server and the sweep go on without `roles`, and `reporting-migrate erase` as the sweep role is refused until it has run with `--sweep-role`.
   The step `fills` (029, ADR 0041) creates a table and needs `roles`, with `--sweep-role` where there is a sweep role: an erasure is refused until that role may delete there. It checks the rows of `audit_events` once, under the table's exclusive lock.
   The steps `kept_results` and `stored_results_index_cleanup` (S25-B1) create no table and need no `roles`. The first builds an index on `assets` inside its transaction, which blocks writes to the table meanwhile: on a
   large store build it beforehand (docs/OPERATIONS.md "Quotas"). The second drops the index the older binary's count read, under the table's exclusive lock, for which it waits at most a minute behind the transactions
   that use the table; when it gives up, nothing has changed and `up` is run again. A server of the older binary that is still running (not ready, by the ledger check) then scans `assets` at every admission it still
   makes until it is rolled, and counts as it always did. The binary that brings the steps has 512 and no longer 64 as the default of `quotas.stored_results`, and no longer counts an issued document's file; a
   configuration that sets the quota keeps its number.
3. Roll the servers **one at a time**: take one out of the balancer (`kill -TERM`; `/readyz` says `draining`), wait for it to exit (0), start the new binary, wait for `/readyz` 200, put it back, next. Binaries that read the jobs of a newer version may destroy them (docs/OPERATIONS.md "Workers and issue jobs"): never run an older worker against a store that holds newer jobs.
4. A rollback is the reverse order with `reporting-migrate down --to N` only where the step's rules allow it.
   A dashboard that was saved with a name (ADR 0037) cannot be read by an older binary, which refuses a design with a field it does not know: during the roll and after a rollback those dashboards open on the newer binary only. Nothing of them is lost.
   A space with more than 16 dashboards (ADR 0039 allows 64) cannot be read by an older binary either: until the newer one is back, none of that person's (or the team's) dashboards open there.
   A space with a template that people fill in (ADR 0041) cannot be read by an older binary: until the newer one is back, none of that person's (or the team's) document templates open there. Nothing of them is lost.

## Tested, and not

Tested here, against real TLS and real RS256 tokens: every refusal of the file and of a start; the whole session (no token 401, wrong audience or scope refused, `/session`, `/capabilities`, a query, a snapshot job, an export in the
object store, the download, a quota refusal); the rotation overlap and removal by reload, changed bindings, a broken file keeping the old configuration; readiness for each reason and its recovery, on PostgreSQL too (the database unreachable through a proxy, the schema rolled back, a privilege granted,
row-level security disabled); a drain with a request in flight, with a job in hand, out of grace (the job left claimable), the exit codes; TLS 1.2 refused; two servers on one database sharing a queue and one identity's quota; a real second process (`internal/servertesthost`).
The `http` adapter (S19-A) is tested against the reference source over loopback TLS with a pinned CA and with mTLS, against hostile sources (redirects,
oversize, slow and malformed answers, every status, answers that do not verify) and through a whole server session (`TestTheShippedRegistryServesAnHTTPSourceEndToEnd`).
Kept results (S25-B2) are tested through a whole server too, on the real clock: a connection that declares `kept_results`, a source that vouches, an export downloaded after its read has
expired and refused when the source revokes, answers that it is unavailable or is gone; and the same source through a connection that does not declare them, refused
(`TestAConnectionThatDeclaresKeptResultsServesAnExportAfterItsRead`, `TestAConnectionThatDoesNotDeclareKeptResultsTakesNoVouchedRead`).
Not tested: a real product's endpoint, a product behind a TLS-terminating proxy, systemd, a real load balancer, a PostgreSQL that enforces TLS and passwords (the throwaway server is `trust` and plain), certificate renewal, a drain of a PostgreSQL-backed worker out of grace, file systems where `O_NOFOLLOW` or owner checks differ,
a non-Linux host.

## Go-live checklist

Every prerequisite of the S04 documents and of this slice, in one list. **Done** means proved by tests in this repository; **Operator** is a task of the deploying organisation that the repository cannot do; **Open** is not done and not the operator's
alone to do.

| # | Item | Status | Where |
|---|---|---|---|
| 1 | The schema is migrated by the migrator role, the ledger is at the binary's version, the profile row is `production` | Done (mechanism) / Operator (run it) | S04-A; `reporting-migrate up`, `init-profile production` |
| 2 | Three roles exist (migrator, application, optionally sweep) with their grants and passwords; the server connects as the application role, which never deletes | Done (the grants and the role check) / Operator (create the roles, passwords in the secret store) | S04-A, S04-H; `reporting-migrate roles` |
| 3 | The store connection is `sslmode=verify-full` against a CA the host trusts | Done (the refusal) / Operator (the PKI, the CA, `sslrootcert`) | S04-A, S04-H |
| 4 | Row-level security is on and the policies are intact; no role of the platform has `BYPASSRLS` | Done (the policies, the role check, readiness `roles`) | S04-C |
| 5 | Retention: a scheduler runs `reporting-migrate sweep` with the sweep role, and its counts are watched | Operator (the schedule and the watch) / Done (the command and the ledger) | S04-B |
| 6 | Quotas are chosen for the organisation's identities and the request cap and pool for its load | Done (the mechanisms and bounds) / Operator (the numbers) | S04-D, S04-G; `quotas`, `max_in_flight`, `store.pool_max_conns` |
| 7 | The object store: bucket, policy, keys in the secret store, a CA if private; artifact files in it | Done (client, start and readiness checks, sweep reconciliation) / Operator (the bucket and its policy, versioning, the keys) | S04-E |
| 8 | Backups of the database **and** the bucket, taken so that the bucket copy is not older than the database's; a restore rehearsed; `verify-objects --deep` before the server starts | Operator (the backup tools and the drill) / Done (`verify-objects`, the invariants, one local drill) | S04-F |
| 9 | Capacity: the numbers of docs/CAPACITY.md are one host's, synthetic, hot-cache and not a plan; a load test on the real deployment | Operator (load test) / Open (no production capacity claim) | S04-G |
| 10 | The cursor key ring: 32+ random bytes in the secret store, rotated by the four-step rolling restart, at most every 90 days | Done (the ring, the rotation proofs) / Operator (generation, custody, schedule) | S04-H |
| 11 | Issuer key rotation by reload: overlap, then removal; the two exposure windows understood (a leaked signing key vs a stolen token, bounded by `max_token_lifetime`) | Done (S04-H proofs, SIGHUP reload here) / Operator (the procedure with the real issuer) | S04-H, docs/ACCESS_JWT.md |
| 12 | Database and object store credentials rotated by a rolling restart with the stated window | Done (the failure side proved) / Operator (the schedule) | S04-H |
| 13 | TLS certificate for the server, renewed before it expires (a restart) | Operator (no automatic renewal) | S05-A |
| 14 | The unit, the user, the file modes, `TimeoutStopSec` above `shutdown_grace`, the balancer pointed at `/readyz` | Operator (the example above is untested) | S05-A |
| 15 | Logs shipped and watched (`worker_failed`, `reload` refusals, `drain_end` with `clean:false`, `http_server_error`); metrics scraped from `metrics_listen` and alerts on `reporting_ready` and the failure counters | Done (the log events, the metrics listener, trace ids in the log and the `traceparent` header, S14-A) / Operator (shipping, scraping, the alerts) / Open (no span exporter; a job's trace is not the admitting request's) | S05-A, S14-A, "Metrics", "Logging" |
| 16 | **The real issuer**: its JWKS, the real bindings (subject, client, tenant, integrations), its lifetime policy, discovery and emergency revocation; the console's client registered for the browser sign-in (public, PKCE S256, the exact redirect URI) and the `sign_in` section filled in | **Open** (waits for the real IdP contract; docs/ACCESS_JWT.md) / Done (the generic sign-in, tested against a fake provider, S15-A) | S02-A, S15-A, "Browser sign-in" |
| 17 | **Each source product implements the reporting source protocol** (catalog, prepared reads, current authorization, and the issue authority when it issues) and **passes `reporting-source-check`** against the endpoint, credential and CA its `http` connection will use | Done (the protocol, the adapter `http` in the shipped command, the reference source and the checker, S19-A) / **Open** (each product's implementation and its passing run, with the product team) | docs/SOURCE_HTTP_PROTOCOL.md, docs/REAL_SOURCE_ONBOARDING.md |
| 18 | **Data reconciliation** with the product: totals, the issue records against the product's numbers after a restore, the grants | **Open** (needs the real adapter) | S03-H, S04-F |
| 19 | **The admission decision** itself: `production_approved` changes only by a code change after it | **Open** | docs/s00/MIGRATION.md |
| 20 | **Kept results** (ADR 0026): for each connection, whether the platform keeps what it makes from the product's reads after they expire (`kept_results`), with the deployment's `retention.results`, `retention.issued` and `quotas.stored_results` chosen with it (one value of each for every connection) and the kept files counted into the store and its backups; the product passes `reporting-source-check -kept-results` and has shown by its own test that it goes on authorizing a read after the read has expired, until the scope it vouched for ends; the two sides are turned on in the order of "Keeping results: the order" | Done (the three lifetimes, the store, the protocol's `scope_expires_at`, the connection's declaration, the checker's K1–K2, the views and the console that say until when a result is kept, the documents, and the deletion before the time by person, product or tenant: S25-A to S25-D, S33-A) / Operator (the decision per connection, the times, the storage, and the end of what an erasure does not reach: backups and old versions of the bucket) / **Open** (each product's vouching and its test) | docs/ADR_0026_RESULT_LIFETIME.md, "Connecting a source product over HTTP", docs/REAL_SOURCE_ONBOARDING.md |
