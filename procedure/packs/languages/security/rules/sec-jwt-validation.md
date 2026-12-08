# JWT validation gaps

A JWT is a claim container, not proof. A token is trustworthy only after the
signature is verified with the expected algorithm and key, and the claims the
application relies on are checked.

## When to flag

- Accepting the token's own `alg`, including `none`; trusting `alg` without
  pinning the expected algorithm(s).
- Decoding without signature verification: PyJWT `jwt.decode(...,
options={"verify_signature": False})` (or `verify=False` before PyJWT
  2.0; later versions ignore that argument), Node `jsonwebtoken.decode`,
  `jose` `decodeJwt` used for authorization, JJWT `parseUnsecuredClaims`
  (`parseClaimsJwt` before 0.12), which reads an unsigned token.
- Algorithm confusion: accepting `HS256` when the key is an RSA/EC public
  key (or vice versa), or letting the library choose the algorithm from the
  token's header.
- Missing `exp`/`nbf` validation, or ignoring `iss`/`aud` in a multi-tenant
  or multi-issuer application.
- A `kid` header used unvalidated in a key lookup (a file path, a database
  or LDAP query), or a `jku`/`x5u` URL followed without an allowlist:
  traversal, injection, or SSRF.
- Trusting claims (`sub`, `role`, `tenant`) before verification, or
  accepting an unsigned token on a hop that nothing else protects
  cryptographically.

## Do NOT flag

- A verified token with pinned algorithms and the required `exp`/`iss`/
  `aud` checks, even if verification is one library call.
- Decoding a token only to read `kid`, or an `iss` checked against the
  allowed issuers, to select the key, where the decoded claims are not used
  for authorization before verification.
- A JWT used only as an opaque lookup key against a server-side session
  store that validates it.
- A test that mints and verifies a fixture token with a test key.
- An OAuth introspection flow that validates the token at the issuer and
  does not trust local claims.
- A library default that already verifies the signature; report the missing
  claim check the application needs, not the library's baseline. A default
  expiry check may apply only when the token carries `exp`.

## Evidence

Quote the decode/verify call and the algorithm/key choice. Name the claim an
attacker can forge and what it authorizes.
