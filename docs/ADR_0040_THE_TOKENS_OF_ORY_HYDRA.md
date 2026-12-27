# ADR 0040 · The access tokens of Ory Hydra

Date: 2026-12-27. Status: **accepted** (Engineering's: how an access token is read; nobody may see more or less by it). It adds to ADR 0019 and to the profile of docs/ACCESS_JWT.md.
Which issuer a deployment trusts, and who is in its bindings, stays the operator's and the product owner's.

## Context

The platform takes an access token of one form, RFC 9068's: the header says `typ: at+jwt` and the scope is a text, `scope`. The provider that the first real product's sign-in is
planned on is Ory Hydra. A token signed by Hydra v26.2.0 was read on 2026-12-27:

    header  {"alg":"RS256","kid":"…","typ":"JWT"}
    claims  aud (a list), client_id, exp, ext, iat, iss, jti, nbf, scp (a list), sub

Three things stand between it and this platform:

1. The type is `JWT`. Hydra has no setting for it.
2. The scope is a list, `scp`. Hydra can be told to write the text as well (`strategies.jwt.scope_claim`), for every product it serves at once.
3. A token is made out to an audience only when the authorization request names it (the parameter `audience`, Hydra's own). Without it a login page that serves several products
   gives the audience it has by default, which is another product's.

## Decision

1. **`issuer.token_profile`** says how the issuer writes its tokens: `rfc9068` (the default, and exactly what was there) or `hydra`. It is one word of the operator's for the whole
   deployment. No token chooses it, and neither profile takes the other's tokens.
2. **`hydra` changes two rules**: the type is `JWT`, and the scope is read from `scp`, from `scope`, or from both, in which case each has to hold the required one. The signature, the issuer, the
   audience, the times, `jti`, the subject and client in the bindings, and the refusal of `act` and `cnf` are the same code for both.
3. **An ID token is still not an access token.** Hydra gives both the same type, so the type no longer tells them apart (RFC 8725 §3.11). What does: an ID token is made out to the client,
   not to the platform, and the configuration is refused when `issuer.audience` is `sign_in.client_id`; it has no `client_id` and no scope; and a token with `nonce`, `at_hash` or `c_hash` is
   refused whatever else it says. Hydra signs the two with different keys, and docs/DEPLOYMENT.md says to give the platform the access tokens' key alone.
4. **The sign-in asks for the audience by name.** With this profile `GET /sign-in` carries `audience`, which is `issuer.audience`, and the console puts it into the authorization request.
   It is not a setting of its own: a second place to write it could only be wrong.

## Alternatives

- **Take `typ: JWT` always.** It would loosen the rule for every deployment, also for issuers that keep to the standard.
- **Configure the type and the name of the scope claim one by one.** More combinations than anybody would test, some of them open.
- **A gateway that signs the tokens anew.** One more thing that holds a key, for two words.
- **Ask for Hydra's text scope and leave `scp` out.** It changes the tokens of every product on that Hydra, and the type would still be refused.

## Consequences

- A deployment without the word does what it did. No migration.
- Hydra's lifetime for access tokens is often short (ten minutes). The console has no refresh token (ADR 0019) and signs out when the token ends, so the platform's client should have an
  hour of its own: Hydra allows it for one client (docs/DEPLOYMENT.md).
- Open as before: the issuer's keys are given by a file and a reload, there is no single sign-out, and a stolen token is good until it ends.

## Checked

Against Ory Hydra v26.2.0 on this machine, with its own store and a script in the place of the login page: the whole sign-in from the authorization request to an open session; the same without
`audience`, which got the default audience and was refused (`SIGN_IN_TOKEN_REFUSED`); the real ID token presented as an access token (401); an hour's lifetime for the one client. Not against a
real login page, and not through TLS.
