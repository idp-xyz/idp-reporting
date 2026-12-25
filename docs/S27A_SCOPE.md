# S27-A · The platform's bearer from the product's authorization server

2026-12-25. ADR 0029 (docs/ADR_0029_WHAT_THE_FIRST_SOURCE_ASKS.md), whose two questions the product owner answered the same day. It is the part of S27 that needs nobody else: Parcel can be built against it, and
so can any product that has an authorization server for its machine clients.

What a deployment sees: nothing, until a connection declares it. No migration, no new dependency, no revision of the source protocol.

## What

- **Options of an `http` connection** (docs/DEPLOYMENT.md): `token_url`, `client_id`, `client_secret_env` in place of `auth_env`, and `token_scope`, `token_audience`, `token_ca_file` where they are needed. A client certificate
  may accompany either bearer; it goes to the source and not to the token endpoint.
- **The adapter** (`adapters/httpsource/credential.go`) asks for a token when it needs one, keeps it in memory, uses it until a minute before it expires (a tenth of its lifetime when that is less), and drops it when the source
  answers 401.
- **The checker** `reporting-source-check` takes the same options as flags. Its rules are the ones it had.
- **The protocol's page** says what the bearer may be, and that a source refuses a read over the bounds with `budget` and does not cut it.

## Made precise

1. **One time for a request.** Waiting for a token is part of the connection's `timeout`, so that a call of the adapter lasts no longer than it did. A slow authorization server leaves the source less time.
2. **The request for a token is nobody's own.** It is not cancelled when the person who caused it leaves; everybody who waits gets its answer, a refusal too. It ends by the same `timeout`.
3. **A failure is not remembered.** The next request asks again, once.
4. **The lifetime counts from before the request**, by the adapter's clock, and `expires_in` is required: a token without it could not be renewed in time. A number in quotation marks is refused.
5. **A late refusal does not take a newer token away.** A 401 drops the token it was sent with and no other.
6. **`token_url` has no query**, as `base_url` has none, and as the token endpoint of the console's sign-in has none.
7. **The configuration file refuses fields named like secrets.** Five of the six options are named so and hold none. Each is let through by its exact name; `client_secret`, `token` and whatever resembles them are refused as before.
8. **Neither `check` nor the start asks for a token**, as neither asks the source: a server starts while the authorization server is away.

## Not in this slice

- Another way for the client to authenticate (`private_key_jwt`, a certificate at the token endpoint): a later option, if a product asks (ADR 0029, alternatives).
- Parcel's own side, an environment, and how identities map: docs/ROADMAP.md, "MR 在等什么".

## Evidence

- `adapters/httpsource/credential_test.go`: the request as it is sent, with an id and a secret that need encoding; the renewal at the second for four lifetimes, and after an answer that was long on its way; one request for 33 callers of whom the first leaves; 30 answers that are
  no token, each asked for once, none followed elsewhere, none shown; an endpoint that is slow, stops half way, or is closed; a refused token; a CA for each host; 22 refused configurations; a client certificate that only the source sees.
- `cmd/reporting-source-check/credential_test.go`: the reference source behind a token endpoint passes every rule with one token; a source that asks for no credential fails A1; a refused client is named at C1.
- `server/httpsource_test.go` (`TestTheShippedServerObtainsItsBearerAsAClient`): from the configuration to the log, which shows neither secret, token, client nor address.
- Not tried: a real authorization server. The test's endpoint follows RFC 6749 and holds the platform to it.
