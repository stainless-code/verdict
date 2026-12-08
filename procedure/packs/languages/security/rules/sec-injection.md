# Injection into an interpreter

Any sink that parses a string as code or syntax — SQL, a shell, a template,
an LDAP or NoSQL query, an OS command — can be reached by input assembled
into that string. Bind values; never build syntax from data.

## When to flag

- String-built SQL or ORM query language such as HQL/JPQL
  (`"... WHERE id = " + id`, `format`, f-string, `%`) reaching
  `execute`/`query`/`raw`.
- A shell command built from input: `exec.Command("sh", "-c", input)`,
  `os.system`, `subprocess(..., shell=True)`, `child_process.exec(input)`,
  backticks.
- A template rendered from request data with autoescaping disabled, or a
  template source built from input (SSTI).
- A NoSQL query with an operator or `$where` taken from the request
  (`{$gt: ""}`), an LDAP filter concatenated from input, or an HTTP header
  built from input without CRLF rejection.
- An `eval`/`exec`/`Function`/`compile` call on a request value.
- A redirect or file path derived from input without an allowlist (cross-ref
  SSRF and path traversal).

## Do NOT flag

- Parameterized SQL, a prepared statement, or an ORM query with bound
  values.
- A process started from an argv array with no shell (Go `exec.Command`,
  Node `execFile`/`spawn` without `shell`, Python `subprocess` without
  `shell=True`), unless the program is itself an interpreter or an input
  argument can be read as one of its options (argument injection).
- A static template with context-aware escaping, or a template whose source
  is a repository constant.
- A command built from a closed enum/allowlist with no user-supplied syntax.
- `JSON.parse`/`json.loads` and `ast.literal_eval` as code injection: they
  do not execute the input, although hostile input to `literal_eval` can
  still exhaust memory or crash the process.
- A test fixture that asserts the injection is rejected.

## Evidence

Quote the sink and the input path. Name the syntax the value changes and the
interpreter that executes it.
