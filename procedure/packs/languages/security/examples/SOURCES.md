# Claims behind `verdict/security`

One line per claim: `claim — sources — check`. The lens states no fact these
lines do not record.
Terms of each source are in [`ATTRIBUTION.md`](ATTRIBUTION.md).

Fact-check: SubQ Savant 1.4, a model from another family than the drafter's,
2026-12-09. `supported` is its verdict. A note after the colon says where a
claim's check differs; `drafter only` means the claim was added or reworded
after that check and only the drafter has read it against its source.

Short sources expand as follows. A page with no anchor and no parenthesized
locator is cited at its opening description (a CWE entry's Description).

- `CWE-N`: `https://cwe.mitre.org/data/definitions/N.html`
- `RFCN#S`: `https://www.rfc-editor.org/rfc/rfcN.html#section-S`
- `API1`, `API3`, `API5`: `https://api-security.owasp.org/editions/2023/en/` then `0xa1-broken-object-level-authorization/`, `0xa3-broken-object-property-level-authorization/`, `0xa5-broken-function-level-authorization/`
- `owasp:P`: `https://cheatsheetseries.owasp.org/cheatsheets/P_Cheat_Sheet.html`
- `go:P`: `https://pkg.go.dev/P`; `godev:P`: `https://go.dev/doc/P`
- `py:P`: `https://docs.python.org/3/library/P.html`
- `node:P`: `https://nodejs.org/api/P.html`
- `java:P`: `https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/P.html`
- `gh:P`: `https://github.com/P`

## sec-broken-authz

- Authorization is a separate decision from authentication. — `owasp:Authorization#introduction` — supported
- API1:2023: an endpoint acting on a client-supplied object id must check the caller's permission on that object. — `API1` `CWE-639` — supported
- A role or identity read from client-modifiable input cannot carry an access decision unverified. — `CWE-807` `CWE-290` — supported
- An access check enforced only in the client does not protect the server. — `CWE-602` — supported
- Binding client input to properties the caller may not change, such as a role, is mass assignment. — `API3` `CWE-915` — supported
- GraphQL nodes and edges reached by id need authorization checks too. — `owasp:GraphQL#access-control` — supported
- Each object accessed needs its own check; checking most requests is not enough. — `owasp:Authorization#validate-the-permissions-on-every-request` — supported
- A server-side check, in middleware, a policy call or a role guard, is the right place to enforce access. — `owasp:Authorization#verify-that-authorization-checks-are-performed-in-the-right-location` `API5` — supported
- Some resources are legitimately public. — `owasp:Authorization#enforce-authorization-checks-on-static-resources` — supported
- A resource can be resolved from the authenticated identity, held in a securely implemented JWT or a server-side session, with no id exposed to the client. — `owasp:Authorization#ensure-lookup-ids-are-not-accessible-even-when-guessed-or-cannot-be-tampered-with` — supported: drafter only

## sec-injection

- Input concatenated into SQL, or into HQL, can change the statement. — `CWE-89` `owasp:SQL_Injection_Prevention#sql-injection-in-orm-query-languages` — supported
- In a shell command string (os.system, shell=True, Node exec), input metacharacters can run other commands. — `CWE-78` `py:subprocess#security-considerations` `node:child_process#child_processexeccommand-options-callback` — supported
- PHP's backtick operator and Ruby's backtick method run their string in a shell. — `https://www.php.net/manual/en/language.operators.execution.php` `https://docs.ruby-lang.org/en/master/Kernel.html#method-i-60` — supported: drafter only
- Disabled autoescaping puts request data into the page unneutralized. — `CWE-79` — supported
- Template source built from input is evaluated by the template engine. — `CWE-1336` — supported
- A client-supplied MongoDB operator changes query logic, and a client-controlled $where runs JavaScript. — `owasp:NoSQL_Security#prevent-nosql-injection` `owasp:NoSQL_Security#examples-of-dangerous-patterns-brief` — supported
- Unescaped input in an LDAP filter can rewrite it. — `CWE-90` — supported
- CR/LF in input reaching an HTTP header can forge the message. — `CWE-113` — supported
- Request data in a dynamic evaluation call runs as code. — `CWE-95` — supported
- An unlisted redirect target is an open redirect, and an input path can leave its directory. — `CWE-601` `CWE-22` — supported
- Bound parameters keep data out of SQL syntax. — `owasp:SQL_Injection_Prevention#parameterized-queries` — supported
- An argv array run without a shell does not interpret shell metacharacters. — `py:subprocess#security-considerations` `go:os/exec#pkg-overview` `node:child_process#child_processexecfilefile-args-options-callback` — supported
- Without a shell, input that the program reads as an option is still argument injection. — `CWE-88` — supported
- Context-aware auto-escaping keeps data in a template from becoming markup. — `owasp:Cross_Site_Scripting_Prevention#framework-security` — supported
- An allowlisted command or argument carries no user-supplied syntax. — `owasp:OS_Command_Injection_Defense#layer-2` — supported
- JSON parsing does not execute its input. — `py:json#module-json` — supported
- ast.literal_eval executes no code but hostile input can exhaust memory or crash the process. — `py:ast#ast.literal_eval` — supported

## sec-jwt-validation

- A verifier that trusts the token's alg can accept none, or an RS256 token re-signed as HS256 with the public key. — `RFC8725#2.1` — supported
- The verifier fixes the allowed algorithms and does not derive them from the token. — `RFC8725#3.1` `https://pyjwt.readthedocs.io/en/stable/api.html#jwt.decode` — supported
- PyJWT verifies the signature by default and skips it with the verify_signature option set to False. — `https://pyjwt.readthedocs.io/en/stable/api.html#jwt.types.SigOptions.verify_signature` — supported: passage quoted by the checker
- PyJWT's verify argument does nothing from 2.0. — `gh:jpadilla/pyjwt/blob/master/jwt/api_jwt.py` (decode_complete) `https://pyjwt.readthedocs.io/en/stable/changelog.html#dropped-deprecated-verify-param-in-jwt-decode` — supported
- jsonwebtoken's decode and jose's decodeJwt return claims without verifying the signature. — `gh:auth0/node-jsonwebtoken#jwtdecodetoken--options` `gh:panva/jose/blob/main/docs/util/decode_jwt/functions/decodeJwt.md` — supported
- JJWT's parseUnsecuredClaims, parseClaimsJwt before 0.12, reads unsigned tokens. — `https://javadoc.io/static/io.jsonwebtoken/jjwt-api/0.12.6/io/jsonwebtoken/JwtParser.html` (parseUnsecuredClaims) — supported
- exp and nbf limit when a token may be accepted. — `RFC7519#4.1` — supported
- Keys must belong to the issuer, and aud must be checked when one issuer serves several recipients. — `RFC8725#3.8` `RFC8725#3.9` — supported
- An unvalidated kid can inject into the key lookup, and a followed jku or x5u URL can be SSRF. — `RFC8725#3.10` — supported
- A key file name taken from input can traverse directories. — `CWE-22` — supported
- Claims from a token whose signature was not verified are attacker-controlled. — `CWE-347` — supported
- none is acceptable only when something else protects the token cryptographically. — `RFC8725#3.2` — supported
- Reading kid, or an issuer then checked against allowed ones, to select the key is part of verification. — `RFC8725#3.8` `RFC8725#3.10` — supported
- Introspection asks the authorization server whether a token is active. — `RFC7662#2` — supported
- PyJWT checks exp only when the token carries it, unless exp is required. — `https://pyjwt.readthedocs.io/en/stable/api.html#jwt.types.Options` — supported

## sec-path-traversal

- Input with .. or an absolute path can escape the intended directory. — `CWE-23` `CWE-36` — supported
- filepath.Join cleans the path and does not confine it. — `go:path/filepath#Join` `owasp:Path_Traversal_Prevention#validate-the-resolved-path` — supported
- pathlib drops earlier segments when a later one is absolute. — `py:pathlib#pure-paths` — supported
- A NUL byte can change what a downstream component reads. — `CWE-158` — supported
- Windows drive-letter and UNC paths are absolute. — `owasp:Path_Traversal_Prevention#windows-paths` — supported
- Archive entry names, symlinks and hard links can send writes outside the destination. — `owasp:Path_Traversal_Prevention#archive-extraction` — supported
- Extraction needs a size limit against decompression bombs. — `CWE-409` — supported
- The base name of .. is .., so taking the base name alone can still step up. — `go:path/filepath#Base` — supported
- filepath.Base returns only the last element: . for an empty path, and a separator for one made only of separators. — `go:path/filepath#Base` — supported: drafter only
- A checked path must not be decoded again or rebuilt from the raw input. — `owasp:Path_Traversal_Prevention#validate-the-resolved-path` — supported
- An upload's filename should be replaced or validated before writing. — `owasp:File_Upload#filename-safety` — supported
- Express res.sendFile takes a relative path only with the root option. — `https://expressjs.com/en/5x/api/response/#ressendfile` — supported
- Mapping an id or an allowlisted name to a server file keeps input out of the path. — `owasp:Path_Traversal_Prevention#avoid-user-input-in-file-paths` — supported
- filepath.IsLocal, added in Go 1.20, is lexical and ignores symlinks. — `go:path/filepath#IsLocal` `godev:go1.20#pathfilepathpkgpathfilepath` — supported
- os.Root, added in Go 1.24, refuses escapes, including through symlinks. — `go:os#Root` `godev:go1.24#directory-limited-filesystem-access` — supported
- Resolving, then checking containment by components or a separator-terminated prefix, rejects .. and absolute escapes. — `owasp:Path_Traversal_Prevention#validate-the-resolved-path` `py:pathlib#pathlib.PurePath.is_relative_to` — supported
- Java's normalize with Path.startsWith, which compares name elements, and Node's path.resolve with a path.relative check are lexical containment checks. — `owasp:Path_Traversal_Prevention#validate-the-resolved-path` — supported: drafter only
- A lexical check in Java or Node misses a symlink under the base directory. — `owasp:Path_Traversal_Prevention#symbolic-links-and-race-conditions` — supported

## sec-ssrf

- Fetching a client URL without confirming the destination can reach unintended hosts. — `CWE-918` — supported
- A hostname allowlist alone does not stop DNS rebinding: check the resolved IP and connect to it. — `owasp:Server_Side_Request_Forgery_Prevention#domain-name` — supported
- Following redirects can bypass validation of the first URL. — `owasp:Server_Side_Request_Forgery_Prevention#application-layer` — supported
- Go's default client follows redirects, stopping after 10 consecutive requests. — `go:net/http#Client` — supported
- Java's HttpURLConnection follows redirects by default. — `java:net/HttpURLConnection#setFollowRedirects(boolean)` — supported
- Python requests follows redirects for every verb but HEAD unless allow_redirects=False. — `https://requests.readthedocs.io/en/latest/user/quickstart/#redirection-and-history` — supported
- Node's fetch follows the Fetch Standard, whose default redirect mode is follow. — `https://fetch.spec.whatwg.org/#concept-request-redirect-mode` `node:globals#fetch` — supported
- 169.254.169.254 (AWS, Google, Azure), metadata.google.internal and fd00:ec2::254 are cloud metadata endpoints. — `owasp:Server_Side_Request_Forgery_Prevention#deny-list-last-resort` — supported
- 169.254.170.2 serves ECS task metadata (version 2). — `https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task-metadata-endpoint-v2.html` (endpoint paths) — supported
- 127/8 and ::1 are loopback, 10/8, 172.16/12 and 192.168/16 private, 169.254/16 link-local, fc00::/7 unique-local, 0.0.0.0 this host. — `https://www.iana.org/assignments/iana-ipv4-special-registry` `https://www.iana.org/assignments/iana-ipv6-special-registry` — supported
- file, gopher, dict and FTP destinations are SSRF channels too. — `owasp:Server_Side_Request_Forgery_Prevention#overview-of-a-ssrf-common-flow` — supported
- Two URL parsers can read different hosts from one string. — `owasp:Server_Side_Request_Forgery_Prevention#url` — supported
- Building the request from an allowlisted entry, with a fixed scheme and path, keeps the destination out of client control. — `owasp:Server_Side_Request_Forgery_Prevention#url` — supported
- Network-layer egress rules can limit which destinations the application reaches. — `owasp:Server_Side_Request_Forgery_Prevention#network-layer` — supported

## sec-timing-compare

- Data-dependent response time reveals security-relevant information. — `CWE-208` — supported
- Content-based short-circuiting comparison is open to timing analysis, so secrets need a constant-time one. — `py:hmac#hmac.compare_digest` — supported
- A comparison that examines only part of a value can accept a wrong one. — `CWE-187` — supported
- hmac.Equal and subtle.ConstantTimeCompare do not leak contents through timing. — `go:crypto/hmac#Equal` `go:crypto/subtle#ConstantTimeCompare` — supported
- crypto.timingSafeEqual is constant-time and throws on unequal byte lengths. — `node:crypto#cryptotimingsafeequala-b` — supported
- hmac.compare_digest may leak lengths and types, not values. — `py:hmac#hmac.compare_digest` — supported
- The time MessageDigest.isEqual takes does not depend on the contents. — `java:security/MessageDigest#isEqual(byte%5B%5D,byte%5B%5D)` — supported
- Rack::Utils.secure_compare is constant-time for equal-length strings. — `gh:rack/rack/blob/main/lib/rack/utils.rb` (secure_compare) — supported
- password_verify and bcrypt.CompareHashAndPassword compare in a timing-safe way. — `https://www.php.net/manual/en/function.password-verify.php` (Return Values) `gh:golang/crypto/blob/master/bcrypt/bcrypt.go` (CompareHashAndPassword) — supported
- PBKDF2's Key only derives bytes, so comparing them is the caller's job. — `go:crypto/pbkdf2#Key` — supported

## sec-unsafe-deserialization

- Deserializing untrusted data without ensuring the result is valid is a weakness. — `CWE-502` — supported
- Loading a pickle or a shelf can execute arbitrary code. — `py:pickle#module-pickle` `py:shelve#module-shelve` — supported
- Data that could be untrusted or could have been tampered with must never be unpickled. — `py:pickle#module-pickle` — supported: drafter only
- marshal is not secure against malicious data. — `py:marshal#module-marshal` — supported
- Java deserialization of untrusted data is inherently dangerous. — `java:io/ObjectInputStream` — supported
- Custom readObject and readResolve methods run during deserialization and are attack surface. — `owasp:Deserialization#clear-box-review_2` — supported
- XMLDecoder cannot practically be made safe on untrusted input. — `owasp:Deserialization#other-deserialization-libraries-and-formats` — supported
- XStream with a relaxed allowlist, or Kryo with registration off, lets input create arbitrary classes. — `https://x-stream.github.io/security.html` (Security Aspects) `gh:EsotericSoftware/kryo#optional-registration` — supported
- Jackson's LaissezFaireSubTypeValidator allows every subtype, and open default typing is risky. — `https://javadoc.io/doc/com.fasterxml.jackson.core/jackson-databind/2.17.2/com/fasterxml/jackson/databind/jsontype/impl/LaissezFaireSubTypeValidator.html` `https://javadoc.io/doc/com.fasterxml.jackson.core/jackson-databind/2.17.2/com/fasterxml/jackson/databind/ObjectMapper.html` (security note) — supported
- PyYAML's full Loader can construct arbitrary objects, and FullLoader is not for untrusted data. — `https://pyyaml.org/wiki/PyYAMLDocumentation` (Loading YAML) `gh:yaml/pyyaml/wiki/PyYAML-yaml.load(input)-Deprecation` (FullLoader) — supported
- yaml.unsafe_load and Loader=yaml.UnsafeLoader are unsafe loaders, like Loader=yaml.Loader. — `owasp:Deserialization#clear-box-review_1` `gh:yaml/pyyaml/wiki/PyYAML-yaml.load(input)-Deprecation` (UnsafeLoader) — supported: passage quoted by the checker
- From PyYAML 6.0 yaml.load requires a Loader, and safe_load builds no arbitrary objects. — `gh:yaml/pyyaml/blob/main/CHANGES` (6.0) `https://pyyaml.org/wiki/PyYAMLDocumentation` (Loading YAML) — supported
- Ruby's Marshal.load and PHP's unserialize can execute code on untrusted input. — `https://docs.ruby-lang.org/en/master/Marshal.html` (Security considerations) `https://www.php.net/manual/en/function.unserialize.php` (Warning) — supported
- node-serialize's unserialize can execute code from untrusted input, and so can an eval-based decoder. — `https://github.com/advisories/GHSA-q4v7-4rhw-9hqm` `CWE-95` — supported: advisory read by the drafter, the checker could not load the CVE record
- BinaryFormatter and LosFormatter deserialize unrestricted types, and BinaryFormatter throws from .NET 9. — `https://learn.microsoft.com/en-us/dotnet/standard/serialization/binaryformatter-security-guide` (opening warning, Dangerous alternatives) — supported
- Data-only formats decoded into fixed types greatly reduce the risk. — `owasp:Deserialization#using-alternative-data-formats` — supported
- ObjectInputFilter restricts which classes deserialize. — `java:io/ObjectInputFilter` — supported
- Verifying a signature before deserializing rejects messages the application did not produce. — `owasp:Deserialization#only-deserialize-signed-data` — supported

## sec-weak-random

- Security values need a cryptographically strong generator. — `CWE-338` — supported
- Math.random, java.util.Random, Python random, Ruby Random, .NET Random, PHP rand and mt_rand are unsafe for security values. — `owasp:Cryptographic_Storage#secure-random-number-generation` — supported
- Python's random uses the Mersenne Twister. — `py:random#module-random` — supported
- math/rand and math/rand/v2 are documented as unfit for security-sensitive work. — `go:math/rand#pkg-overview` `go:math/rand/v2#pkg-overview` — supported
- From Go 1.22 the unseeded top-level functions of math/rand and math/rand/v2 use ChaCha8. — `godev:go1.22#math_rand_v2` — supported
- The PCG source is unfit for security-relevant purposes. — `go:math/rand/v2#pkg-overview` — supported
- java.util.Random, which Math.random uses, is a 48-bit linear congruential generator. — `java:util/Random` `java:lang/Math#random()` — supported
- A seed taken from the time or process id is predictable. — `CWE-337` — supported
- Version 1 UUIDs are a timestamp plus a MAC address, not random. — `owasp:Cryptographic_Storage#uuids-and-guids` — supported
- A predictable identifier must not act as an unguessable token. — `CWE-330` `RFC9562#8` — supported
- crypto/rand, secrets, SecureRandom, random_bytes and crypto.randomBytes, randomInt and randomUUID are secure sources. — `owasp:Cryptographic_Storage#secure-random-number-generation` `go:crypto/rand#pkg-overview` — supported
- Randomness with no security role may use an ordinary generator. — `owasp:Cryptographic_Storage#secure-random-number-generation` — supported
- A version 4 UUID is only as random as its generator; Node's and Java's use a cryptographic one. — `owasp:Cryptographic_Storage#uuids-and-guids` `node:crypto#cryptorandomuuidoptions` `java:util/UUID#randomUUID()` — supported
- A keyed MAC over a counter takes its secrecy from the key, not the counter. — `RFC4226#5` — supported
- A fixed seed reproduces the sequence. — `py:random#notes-on-reproducibility` — supported
