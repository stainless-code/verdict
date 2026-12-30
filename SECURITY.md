# Security Policy

Verdict reviews hostile pull requests and executes agent-supplied
verification commands. That makes its trust boundary load-bearing:
please report vulnerabilities privately so a fix can land before
details go public.

## Reporting a vulnerability

Use **GitHub private vulnerability reporting**: the repository's
Security tab → Advisories → _Report a vulnerability_. Do not open a
public issue for anything you believe is a security bug.

Include the verdict version (`verdict --version`), the install route
(installer script, npm, Homebrew, skill copy, or source build), the
verb and flags involved, and steps to reproduce. Redact tokens and
private repository data from the report.

We aim to acknowledge reports within 3 business days, agree a fix and
disclosure timeline with you, and credit you in the release notes
unless you prefer to stay anonymous.

## Supported versions

Pre-1.0, only the latest release is supported with security fixes.
Upgrade with `verdict upgrade` (or re-run the installer) and re-check
before reporting: many findings are already fixed on the latest tag.

## Scope

In scope (highest priority first):

- `verify --sandbox`, the enforced boundary: mount and namespace isolation
  under `bubblewrap` on Linux, with no capability even for root, and a system
  call filter that refuses the command a connection to any unix socket of the
  host (stream and seqpacket `socketpair` stay allowed) and every kernel
  keyring (the operator's `sandbox.verify_unix_sockets` opens the sockets in
  its view, never the keyring); under
  `sandbox-exec` on macOS, the network and
  Mach service denial (default-deny with one lookup-only allow, so no
  keychain, preference, pasteboard, LaunchServices, AppleEvents, or launchd
  channel acts for the command), the denial of the `lsopen`,
  `appleevent-send`, `job-creation`, `distributed-notification-post`, and
  cross-process `signal` operations, the denial of every write outside the
  reviewed root (the snapshot `verify` runs in) and the per-run private
  `TMPDIR`, and the read denial of the
  credential table and the shared host temp roots; the credential-path hiding
  on both, a credential created or replaced while the command runs included;
  and the `sandbox-unavailable` refusal that never degrades to an
  unwrapped run or to the network-only mode. **`sandboxed` means exactly that
  full shape** — `"sandboxed": true` in the patch record, the deep-group
  receipt, or `--json` data asserts `bwrap` or `sandbox-exec` enforced it. An
  escape from that sandbox, or a run that records `"sandboxed": true` without
  the enforcement (or for the network-only mode), is a vulnerability. One
  macOS residual is documented, not a finding: a sandboxed launch can read
  the environment of the operator's
  [other processes](#other-processes-environments-on-macos).
- `verify --sandbox-network-only`, the explicit Linux opt-in
  (`unshare --user --map-root-user --net`): the promise is network isolation
  alone, a `sandboxMechanism: "unshare-net"` record that never claims
  `sandboxed`, the warning on every run, and the `sandbox-unavailable`
  refusal on every other host. A route to the network that does not go
  through a filesystem path is a vulnerability. Reaching the host
  filesystem, the host `/proc`, or a filesystem unix socket (`docker.sock`,
  the `ssh-agent` socket) is the documented boundary of this mode, not a
  finding.
- Under `--sandbox`, the reviewed repository's git control files are part of
  the boundary: writes to `<root>/.git`, the git directory a `.git` file
  names, and a linked worktree's common directory are denied on both
  platforms; on macOS so is creating any `.git` path below the root. On both
  platforms a symlinked `.git` or git pointer file, a git directory that is
  the reviewed root or holds it, a pointer that reaches inside the root
  under another spelling (letter case, a macOS firmlink), a git control file
  with a second hard link (object payload — loose objects, packs, and the
  commit-graph and pack-list caches of each git directory, submodules'
  included — excepted; `objects/info/alternates` is not payload), and a git
  control file outside `hooks/` that is a symlink into the root refuse `sandbox-unavailable` ("inside the root" is
  decided by file identity); on Linux
  so does a root whose repository cannot be pinned read-only (no `.git`, a
  git pointer that does not resolve, or a git location whose walk passes
  through a symlink or a missing component inside the root, a link reached
  through an outside-root link included), and a root or `verify.share`
  directory that would show a credential path. A sandboxed command that plants a hook or a
  `.git/config` key for the root's repository, for a nested repository or
  submodule whose `.git` existed when the sandbox started, through any
  submodule path in the root's index, or (on macOS) through any new nested
  `.git`, is a vulnerability. Out of scope: the rest of the working tree is
  the PR's content and writable by design, and so is hook code or config the
  operator keeps in the tree (a `core.hooksPath` directory, a `.git/hooks/`
  symlink into the tree, an `include.path` naming a tree file), and on Linux a new nested `.git`
  in a subdirectory that is no submodule path is a documented residual of
  `bwrap`, which can only protect paths that already exist (git honors it
  only when it runs in that subdirectory, as an editor or repository
  scanner that discovers nested repositories may).
- `run --agent` and `loop` review launches: every review launch runs in its
  own disposable copy of the reviewed tree, never in the operator's checkout,
  and only the artifacts that launch is expected to write come back — each a
  lone regular file within its cap, read from a pinned copy as the very file
  the walk saw, and written atomically into the pinned bundle — while anything
  else it wrote inside the copy's wrapper is discarded and named in a
  warning. That warning compares size, modification time, and mode for every
  file of the snapshot, and content for files up to 1 MiB within a budget of
  64 MiB or 16,384 files per launch, spent in walk order: a larger file, or one
  past the budget, that is rewritten to the same size with its modification
  time restored is neither detected nor named (the manual states the same
  residual). A write beyond the wrapper is not discarded by the copy: the OS
  review sandbox (below) blocks it on macOS and Linux, and `claude`'s
  (while the operator's own Claude settings allow no write tool) and
  `codex`'s own tools (where it runs in its own sandbox) keep them in their
  copy; on Windows, which has no OS
  sandbox verdict can apply, and under `--allow-unsandboxed-review`, nothing
  blocks it for another agent, and the sandbox's own residuals are tracked
  in STA-540. A copy holds no symlink,
  no `.git` or `.verdict/state` of the tree's in any case, and no pointer into
  the operator's repository, and neither does the shared snapshot it is made
  from; outside a git checkout it holds the bundle alone.
  Nothing in the reviewed tree changes how the review agent runs: a review
  loads its source and instruction files (`AGENTS.md` and the like, text the
  model reads) and nothing executable. No copy holds a plugin, hook, MCP,
  command, agent, tool, skill, or settings path an agent CLI reads, at any
  depth, for any agent (the manual's Review configuration lists them),
  whether it comes from the tree or the bundle; the identity probe runs in an
  empty directory under the operator's cache directory with a launch's
  environment; and a launch refuses when another user owns such a path in a
  directory above its copy. On macOS and Linux, a probe and a launch verdict
  does not sandbox also refuse when another user can write to any directory
  above the one they start in, a group counting unless the host is Linux, can
  list all of the group's members, and finds nobody but the operator among
  them; owners, permission bits and access control lists are read, and Windows
  is not covered. Not review
  launches, and outside this rule: the loop's fix spawn, which loads the
  configuration of the checkout it edits; a command `--print` renders for the
  operator to run; and `verify --sandbox`, whose verifier commands come from
  the reviewed tree by design. An operator-defined agent that reads project
  configuration under a name the manual does not list is the operator's to
  configure.
  A review without `--allow-shell` or `--allow-agent-tooling` also starts no
  tooling of the agent's own that runs code from the reviewed tree: no
  language server, formatter, linter, dependency install, hook, or test run
  that the agent starts by itself. A review launch and its identity probe set the switch an agent
  documents, and an agent with none, or one nobody can check, refuses
  `agent-runs-code` before anything starts, as does every agent defined in
  `settings.json`:

  | A review with the shell denied     | Agents                                                                                                                                                                  |
  | ---------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
  | sets the agent's switch            | `claude`, `kilo`, `opencode`, `qwen`                                                                                                                                    |
  | launches: starts nothing by itself | `cline`, `codex`, `dcode`, `dexto`, `forge`, `gemini`, `goose`, `jazz`, `kimi`, `kiro`, `kode`, `mcode`, `neovate`, `pi`, `vibe`, `zcode`                               |
  | refuses: no switch turns it off    | `autohand`, `continue`, `copilot`, `crush`, `grok`, `hermes`, `kimchi`, `openclaw`                                                                                      |
  | refuses: closed source, unverified | `adal`, `agy`, `amp`, `auggie`, `bob`, `codearts`, `codebuddy`, `commandcode`, `cortex`, `cursor`, `devin`, `droid`, `fx`, `junie`, `pa`, `qoder`, `qodercn`, `rovodev` |

  The manual's Review configuration gives each agent's switch and source. A
  review without the opt-in that starts an agent of the last two groups, or
  one with a switch without it, is a vulnerability. Not covered: what the
  model runs with its own tools (the next rule); a `claude` language server that serves `.json` files, or that a
  write grant of the operator's own lets an edit start; hooks, plugins, and
  tools the operator configured; managed configuration that outranks a
  switch; and a command `--print` renders.
  A review also runs no command its model writes. Each shipped agent declares
  what its model can run on a review launch, and one that is not known to have
  no shell refuses `agent-has-shell` before anything starts, as does an agent
  defined in `settings.json` without `"shell": "none"`. A sandbox around a shell
  limits what a command reaches and does not count as denying it:

  | The model has                        | Agents                                                                                                                                                                                                                                                                                           |
  | ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
  | no shell: reviews                    | `bob`, `claude`, `codebuddy`, `continue`, `copilot`, `droid`, `grok`, `kilo`, `kode`, `neovate`, `opencode`, `pi`, `qwen`, `vibe`                                                                                                                                                                |
  | a confined shell: refuses            | `codex`                                                                                                                                                                                                                                                                                          |
  | a shell verdict cannot deny: refuses | `adal`, `agy`, `amp`, `auggie`, `autohand`, `cline`, `codearts`, `commandcode`, `cortex`, `crush`, `cursor`, `dcode`, `devin`, `dexto`, `forge`, `fx`, `gemini`, `goose`, `hermes`, `jazz`, `junie`, `kimchi`, `kimi`, `kiro`, `mcode`, `openclaw`, `pa`, `qoder`, `qodercn`, `rovodev`, `zcode` |

  Only `--allow-agent-shell` (or `--allow-shell`) on the command line accepts
  such an agent: no environment variable, settings key, repository file, or
  base commit does. A review without it that starts an agent of the last two
  rows, or one of the first without its denial, is a vulnerability. Not
  covered: MCP servers, plugins, and tools the operator configured; a later
  release of an agent that adds a way to run commands the linked source does
  not show; a command `--print` renders; and what an opted-in agent's commands
  can read, its own login among them.
  Also in scope: the shell denial every review launch carries unless
  `--allow-shell` is set (each agent's flag or settings value is in the manual;
  the operator may not pass the flag the denial uses), `claude`'s `--setting-sources=user` and
  `--strict-mcp-config`, the project-configuration switches a review launch
  sets for other agents, and the flags a review launch owns, the workspace
  sandbox with `/tmp` excluded that `codex` runs in where it keeps its own, the private TMPDIR, and `claude`'s
  review write grant, scoped to the launch's own directory inside the bundle
  copy, with the pre-launch walk that refuses a symlink, a non-regular entry,
  or a hard-linked file in the bundle. A review launch that runs in the
  checkout, copies back a file outside its expected artifacts or through a
  link, runs in a copy holding a symlink or a path back to the operator's
  repository, loads the reviewed tree's own agent configuration, runs without
  the denial, or carries a grant verdict renders wider than the launch's own
  bundle directory, is a vulnerability. The shared snapshot is
  symlink-free, owner-only read-only, and fingerprinted by path, mode, size,
  and modification time, plus inode and change time on unix: any write to it
  there, even one that restores the size, mode, and modification time,
  refuses every later copy. On Windows the fingerprint holds the first four
  alone, so a same-size rewrite that restores the modification time is not
  detected.

- The review sandbox around every review launch (`run --agent` finders,
  cross-checks, repair rounds and drain, `loop`'s review, `demo` and
  `backtest` reviews; not the loop's fix spawn, which edits the checkout by
  design), applied to every launch through verdict's own process runners and
  any wrapper around them — only a test double that declares it simulates
  its processes skips it. On macOS the launch runs under `sandbox-exec` with
  a generated profile; the network stays open so the agent reaches its model
  API, but it reaches no loopback service by default (below), and the launch
  leaves the model no tool to search or fetch the web with. On Linux it runs
  under `bwrap` in a network namespace of its own with no route anywhere, and
  holds no capability there, even when verdict runs as root. The
  one way out is a CONNECT proxy verdict runs for that launch, behind a token
  of its own, which tunnels only to the agent's provider hosts, the hosts the
  operator lists under `sandbox.egress_hosts`, and the host loopback ports
  listed under `sandbox.loopback_ports`. A listed host is checked at the
  address it resolves to as the proxy connects: loopback, unspecified,
  link-local, multicast, cloud metadata addresses, and their IPv4-mapped and
  NAT64 spellings are refused, and so is a name that resolves into the shared
  address space (`100.64.0.0/10`) or to any other address of the machine's
  own, so a name that rebinds opens nothing on the machine. One launch holds at most 128 connections, and a tunnel silent for
  15 minutes is closed. A row that has not been seen reaching
  its model through that proxy refuses `review-sandbox-unavailable`, as does a
  host whose `bwrap` cannot make the namespace. The bound is verdict's sandbox,
  so a row that runs its own sandbox instead — codex on macOS, whose
  `--sandbox workspace-write` the launch hands it — gets no loopback rule from
  verdict at all. A review agent can write only its launch's
  answer folder and private `TMPDIR` (which holds the throwaway
  homes opencode, codex and pi get there — `XDG_DATA_HOME`/`XDG_STATE_HOME`,
  `CODEX_HOME`, `PI_CODING_AGENT_DIR` — seeded with no-follow copies of
  their logins and model configuration, a linked or hard-linked source
  refusing, for every review launch, sandboxed or
  not), and, for claude alone, its debug log, its login's token refresh while
  the shell is denied, its macOS CLI cache, and its launch's own
  `~/.claude/projects/<slug>` (made before the launch and removed after),
  and the devices a process needs; no other
  row writes anything under the real `HOME`. It cannot write
  anything a later session loads as instructions or code or trusts
  (`~/.claude.json`, claude's settings, hooks, plugins, shell snapshots,
  sessions, todos, file history, backups and caches, every project's memory
  and every other project, all of `~/.codex` — its login, config, cache,
  scratch, `tmp/arg0*` PATH shims, sessions, goals and memories —
  `~/.config/opencode`, opencode's real data and state directories — its
  shadow git repositories, database, managed tools and packages — and all
  of `~/.pi`, including `auth.json`, whose `!command` values run), any other
  dotfile in `HOME`, the rest of
  `~/.config`, the operator's checkout, the execution's shared snapshot, or
  another launch's snapshot directory, and it cannot replace a data
  directory with a link (its own entry is pinned, a linked state path
  refuses, and the state is re-checked before every launch). It cannot read
  the credential table `verify --sandbox` hides (`~/.ssh`, `~/.aws`, gh and
  glab tokens, `.netrc`, `.git-credentials`, the saved logins each catalog
  agent declares, listed in the manual under "Agent login files" (opencode's
  whole data directory among them: logins, MCP logins, and the database that
  holds them), the X11
  cookie, the 1Password, Bitwarden and Secretive ssh-agent socket
  directories, the rest of that list and the variables that relocate them), nor
  a file, directory or link beside one of those whose name starts with its
  name (a backup, a refresh's temporary file) or what such a link leads to,
  except its own login where allowed, nor the host temp roots (and on Linux
  `/run`). A location created or replaced while the launch runs stays unread
  too. On macOS it cannot connect to a unix socket beyond the resolver's and
  syslog's, cannot open a connection to `127.0.0.1` or `::1` (a service that
  runs code, a Docker TCP API or a debugger port among them, needs no
  credential file to be an escape route) except a loopback port the operator
  lists under `sandbox.loopback_ports` in settings, and, for opencode, the one
  IPv4 port of the server verdict starts for that launch (opencode's own
  private server binds a port nothing can set, so verdict binds the server's
  port itself: a port another process holds on 127.0.0.1 fails the launch
  rather than moving, a holder on the wildcard address does not stop the
  server and gains nothing, since only the launch's credential is answered,
  and the launch ends the server with the client, its process group's kill
  covering a crash) — a listed port is trusted,
  so anything listening on it is reachable by the agent; only a JSON integer
  from 1 to 65535 is accepted, at most 64 of them, and anything else refuses
  `bad-settings` before any launch — and cannot look up a Mach service beyond
  the allowlist
  (directory lookups, trustd, SystemConfiguration, and for claude without
  `--allow-shell` the keychain brokers) — so no preference write,
  pasteboard, keychain (but claude's own while its shell is denied), LaunchServices registration, login item, window server, or
  Shortcuts. On Linux it cannot connect to a unix socket of the host, by path
  or by abstract name, or use a kernel keyring: a system call filter refuses
  both, and a launch that cannot load it does not run. The operator's
  `sandbox.review_unix_sockets` opens the sockets the launch can see, warned
  each run, never an abstract one or the keyring. It cannot reach an unlisted
  service on the host's loopback; it cannot reach
  a host the proxy does not list, whether or not its client reads the proxy
  variables; and other processes' environments are hidden (a private PID
  namespace). It inherits no socket
  or display variable, and it cannot push input into the operator's
  terminal: it starts in a session of its own with no controlling terminal,
  and on macOS every read, write, and ioctl on `/dev/tty` and `/dev/ttys*` is
  denied. codex's throwaway home gets only the model, provider, and
  connection keys of the operator's `config.toml` — never its MCP servers,
  `notify` or hook commands, profiles, or sandbox settings, which codex would
  start or apply outside every sandbox. A sandbox policy that
  cannot be built refuses the launch. A review launch that writes, reads,
  connects, or reaches a service past that policy is a vulnerability. Not
  boundaries, and so not findings: everything else stays readable (the agent
  reads the tree and its own config; on Linux a sibling launch's snapshot
  outside a hidden temp root too); claude reads `~/.claude.json` under
  `--allow-shell` as well, a `/login` API key saved there included; a key you
  type into an agent's general settings or model file, and the login of an
  agent whose store the manual says is not established, are not hidden; on Linux a credential path replaced by
  renaming a directory above it that is outside your homes and that you
  neither own nor can write, which takes another user; on both platforms a
  credential linked or moved, alone or with a directory above it, deeper into a
  readable directory (path rules cannot see it); on Linux a credential first
  written after the launch was planned and moved, not linked, onto a shown path
  before it is mounted; on Linux, with `sandbox.review_unix_sockets` set,
  whatever listens on a socket the launch can see; the proxy's list is a matter of trust, not inspection —
  verdict never reads the tunnel, so an allowed provider host takes data under
  any account, a diff that talks an agent into it can send what the agent read
  to that provider under someone else's key, and whatever answers on a listed
  host or loopback port is the agent's to talk to, at a private or LAN address
  too, and at a shared-space address or the machine's own when the operator's
  entry spells it;
  behind the operator's own proxy, a name
  only that proxy resolves goes where the proxy sends it, since verdict can
  check only what the name resolves to on the machine; on macOS a service bound to the
  machine's own non-loopback address stays reachable, and so does one bound to
  a loopback alias — the profile's `remote ip` host can only be `*` or
  `localhost`, and `localhost` is the name resolution of `127.0.0.1` and
  `::1`, so `127.0.0.2` and the rest of 127.0.0.0/8 are outside what Seatbelt
  can spell; and a debugger attach
  is what macOS itself refuses, not what the profile closes — while Developer
  Mode is off, the default, `task_for_pid` and `lldb -p` fail against a
  same-user process with the same error inside and outside the sandbox, so
  the profile claims nothing about a host where the operator enabled it
  (STA-572). Without `--allow-shell`, Claude Code's
  login file stays writable on Linux and macOS so it can renew its token. A review would
  have to get past Claude Code's own permissions to replace the file. The
  launch denies shell tools, scopes the write grant to the review folder,
  and starts no MCP servers. With `--allow-shell`, verdict's review sandbox
  hides the login file and its siblings in Claude Code's active configuration
  directory on both platforms. Linux masks files present at launch. On macOS,
  the sandbox also closes the login keychain. An agent the operator opted in
  has a live shell inside the sandbox. On Linux `codex` runs in verdict's
  sandbox with its own turned off (`--sandbox danger-full-access`, since the two
  do not nest), so everything above bounds the commands it runs. On macOS and
  Windows `codex` runs in its own `--sandbox workspace-write` sandbox instead —
  a nested macOS Seatbelt profile fails — so codex confines its writes to the
  snapshot but nothing hides the credential table from its reads. On Linux
  `--allow-agent-shell` with `--allow-unsandboxed-review` keeps codex in its own
  sandbox the same way, unless arguments after `--` set its sandbox or
  approvals, which then run it in neither, where nothing keeps the credential table or the kernel keyring from the
  commands it runs. On Linux a `bwrap` that is installed but
  does not pass its probe, however it fails, refuses every agent verdict
  sandboxes. A host that cannot sandbox the launch (Windows, Linux without `bwrap`,
  macOS where `sandbox-exec` is missing or fails its probe) refuses
  `review-sandbox-unavailable` for every agent verdict sandboxes, `claude`
  included, so no review reads the credential table in the host's network
  unasked; off Linux, `codex` (its own sandbox, no operator flag deciding it)
  still runs there with a warning that its reads are not confined.
  `--allow-unsandboxed-review` (on `run` and `loop`) runs every launch without
  the sandbox, warned, which is the operator's choice. Without the sandbox only `claude` and `codex` stay in
  their copy through their own tools, `claude` only while the operator's own
  Claude settings allow no write tool (the opt-out does not check them); the opt-out accepts that any other
  agent can climb out with `..` or an absolute path — to a sibling launch's
  live copy (forging the artifact it hands back) or anything the operator's
  user can write — and read the credential table, so what an opted-out
  review does there is not a finding.
- The `verify` gate's own contract: `verify` executes the agent's claimed
  proof (`verifyCmd` via `bash -c`, 300s watchdog, tail recorded into the
  patch record). The pre-exec refusals are a **tripwire, not a boundary**: the
  gate refuses the spellings it knows, and a `verifyCmd` spelling it does not
  know executes inside whatever boundary you gave it — that ceiling is
  documented in the [manual](docs/manual.md#hostile-pr-sandbox-recipe) and a
  hit on it is a gate gap to report and arm, not a vulnerability. What is in
  scope is the tripwire's own promise: a command that runs after the gate
  refused it, a spawn that happens before the refusal, a refusal that names
  the wrong reason, or a spelling the docs and the fuzz corpus claim refuses
  while it executes.
- The installers (`install.sh`, `install.ps1`): archive checksum, cosign
  verification pinned to the release's published build commit and to a
  push-triggered run, atomic replace, no execution before verification. A
  verification bypass, a path that runs an unverified download, or an install
  that accepts a release without `commit.txt` is a vulnerability.
- The `upgrade` channel: verified self-replace for
  installer-managed installs, owning-manager delegation otherwise
  (never privilege escalation, never background checks).
- The `setup-verdict` action and the skill install/bootstrap paths
  (`install-skill.sh`, `verdict skill install`,
  `scripts/verdict` bootstrap): same bar — no unverified execution,
  no writes outside installer-owned directories.
- Fetched diffs and review comments are untrusted input throughout;
  prompt-injection handling and secret redaction in recorded tails
  are in scope where they cross a trust boundary.
- Control-plane integrity: the review controls (`.verdict/config.json`,
  `.verdict/kb.jsonl`, `.verdict/learnings.md`, and `.verdict/overrides/`
  fragments) are read from the PR base commit and
  snapshotted into the bundle, so a pull request cannot edit the rules
  it is judged by. `post` and `record` refuse a missing or drifted
  snapshot (`controls-unavailable`, `controls-stale`). Any path where
  head bytes steer a review without the recorded
  `--allow-head-controls` opt-out is a vulnerability.
- The verification receipt: `record` and `post` flip a `VERIFIED` claim to
  `addressed` only on the bundle's `verify-receipt.json`, which
  `verdict verify` alone writes. It binds the command, the finding, and the
  git tree of the content the command ran on — a snapshot of that content
  outside the user's checkout: reads that resolve inside the snapshot see the
  snapshot, while a path resolving outside it (an absolute path, or a symlink
  the tree carries) reaches the real filesystem, read-only under `--sandbox`
  and possibly hidden by its rules — and verify writes it only through the bundle directory it
  pinned before the command ran (a symlinked bundle refuses; a bundle moved
  or replaced mid-run records nothing). A path where a claim flips without a
  passing receipt for its command, finding, and the graded content's tree — a
  pass read from `patch.json`, a `triage[]` rationale, content that changed
  after verify, content outside the reviewed bundle (an untracked file), or a
  command that reaches the user's checkout from the snapshot and changes what
  the receipt names — is a vulnerability. The one deliberate exception is
  `verify.share`: ignored directories the operator lists in the bundle's base
  config (the PR base commit, or `HEAD` for a local bundle) join the snapshot
  and can influence a passing receipt. The receipt records them in `shared`,
  `verify` and `gate` show them, and under `--sandbox` they are read-only; a
  shared path that is tracked, not ignored, or not listed in that config, or
  one writable under `--sandbox`, is a vulnerability. So is any code the checkout controls
  running while `verify` makes the snapshot, before the sandbox exists: a git
  hook (including through a `core.hooksPath` that names tree content), a clean
  or smudge filter (git-lfs included), or an fsmonitor program; and so is a
  run that falls back to the user's checkout when the snapshot cannot be made.
  The same holds for every other git call verdict makes on reviewed content
  (`fetch-local`, `fix --test --commit`, `backtest` replay): a hook, an
  fsmonitor, a textconv or external diff driver, or a smudge filter on a
  checkout verdict writes is a vulnerability. Clean and process filters (a
  driver's `clean` or `process` command) on the operator's own working tree
  run by design. The receipt defends against claims nobody observed, not
  against a process with the operator's own file access: such a process
  can rewrite the receipt or `findings.json` directly, so forging the
  receipt that way is out of scope.
- Process extensions (`docs/extensions.md`). An extension is a program the
  operator listed in their own settings by absolute path and `sha256`, and it
  runs only when asked for by name, under `bubblewrap` on Linux or
  `sandbox-exec` on macOS. What runs is a private copy of the bytes that were
  hashed, the tools' included. **It cannot** reach the network, or on Linux open
  a Unix socket or use a kernel keyring; write anywhere but its private run directory; read the
  credential table and agent logins, the reviewed checkout, its other worktrees
  or git directory, or the shared host temp roots; or inherit the operator's
  environment. It sees a read-only copy of the reviewed content without
  excluded, secret-adjacent, or privacy-withheld paths. **It can** read the
  other files the operator's account can read, so listing a program is trusting
  it with those. Each of these is a vulnerability: running a program the
  settings do not list or whose digest changed; running one another user could
  replace; running one unsandboxed; a repository adding to or changing the list;
  an escape from the bounds above; a limit on time, CPU, memory, or output that
  does not stop the run; and program output that reaches a verified finding, a
  gate, or a terminal as anything but inert, untrusted candidates. Known limits:
  the memory limit is sampled, so a short spike can pass; it counts the pages
  the program's processes hold, so the sandbox refuses shared memory instead
  ([what is counted and refused](docs/extensions.md#memory)), and it does not
  count kernel buffers, on Linux the file cache of what the program writes, or
  on macOS memory in a Mach message not yet received, which Seatbelt cannot
  block; the file-size limit is per file; a script's interpreter and the libraries a program loads are not
  pinned; and on macOS a program can read the environment of the operator's
  [other processes](#other-processes-environments-on-macos).
- Processes left behind on macOS. A sandboxed review, verify command, or
  extension that outlives its run is found by the sandbox profile it inherited
  and killed, whatever session or parent it moved to. One surviving the run is a
  vulnerability.
- The write posture of `mcp`, `serve`, and `lsp` (`docs/manual.md` § Write
  posture). Each of these is a vulnerability: any write through a `serve`
  bound to a non-loopback `--host`, or under `--read-only` on any surface; a
  `serve` write that passes without the session token, the CSRF token, or the
  Host and Origin checks; and a host post from `serve` without `--allow-post`
  plus a confirmed preview, its single-use nonce, and a matching payload
  digest. On `lsp`, so is a write or a check that runs without an explicit
  `executeCommand`, a `verdict.verify` that runs outside the enforced sandbox,
  and stored finding text that renders in a hover as an image, HTML, or a link
  whose text hides its target.

Out of scope: a `verifyCmd` spelling the string gate does not know (the
documented tripwire ceiling above — send it, it gets armed and added to
`evals/fixtures/verify-fuzz-corpus.tsv`), documentation typos (open a regular
issue), missing
hardening wishes with no exploit path (open a feature request), and
vulnerabilities in `apps/docs` build-time dependencies that never
reach the published static site (still reportable, assessed by
reachability).

## Other processes' environments on macOS

Documented, not a finding: on macOS every sandboxed launch (review,
`verify --sandbox`, process extension) can read the arguments and environment of
the operator's other processes through the `kern.procargs2` sysctl, unless the
target runs restricted, as Apple's platform binaries do. A review keeps the
network, so a token read this way can leave the host; a verify command and an
extension have none, but can put it in their output.

Tried under `sandbox-exec` against a secret planted in a sibling process, each
followed by whether a direct `sysctl` call still read it:

- `(deny process-info*)`, alone or allowing back `(target self)` or
  `(target same-sandbox)`, and `(deny process-info* (target others))`: read.
- `(deny sysctl-read)`, `(deny sysctl-write)`, `(deny sysctl*)`: read.
- `(deny sysctl-read …)` naming `kern.procargs2`, the `kern.procargs` prefix,
  or `^kern\.proc`: read.
- `(deny mach*)`, `(deny mach-task-name)`, `(deny mach-priv-task-port)`,
  `(deny system-info)`, `(deny system-privilege)`: read.
- A `(deny default)` profile allowing process execution and file reads: read.
- `(deny syscall-unix (syscall-number SYS_sysctl))`, in profile versions 1 to
  3: read. The call stays open while the profile allows any sysctl.
- That rule with `(deny sysctl*)` or `(deny sysctl-write)` and some sysctls
  allowed back by name: read.
- That rule with `(deny sysctl*)` or `(deny sysctl-write)` and none allowed
  back: blocked, along with every other sysctl, and a Go program, `node` and
  the `claude` CLI crash at startup.

`ps` is setuid and `sandbox-exec` refuses to start it, which does not help: a
direct call, or a re-signed copy of `ps`, reads the same data. verdict warns,
naming the variables and never their values, when its own environment carries one
that counts. A variable counts when its value is at least 8 bytes and its name,
in any case and ignoring trailing digits and underscores, ends in `token`,
`secret`, `key`, `password`, `_pat`, `_auth`, `_credential`, `_credentials`,
`_pass`, `_pwd` or `_passphrase`, or is `AWS_ACCESS_KEY_ID`, `SSH_AUTH_SOCK` or
`SSH_AGENT_PID`. A review leaves out the variable its agent signs in with, which
it hands to the agent: `ANTHROPIC_API_KEY` for `claude`, `OPENAI_API_KEY` for
`codex`, `GEMINI_API_KEY` for `agy`. A `claude` review whose only secret is
`ANTHROPIC_API_KEY` therefore does not warn; `verify --sandbox` and a process
extension count all three. verdict looks only at its own environment, so no
warning does not mean there is nothing to read. It neither edits other processes
nor refuses to launch. A route to another process's environment that does not go through
`kern.procargs2`, or a profile that could deny that sysctl while the programs
verdict launches still start, is in scope.

## Assurance case and audit

The structural argument behind this policy is
[`ASSURANCE_CASE.md`](ASSURANCE_CASE.md): the threat model, the base-owned
review controls, the secret shield and scope preview, the evidence gates, the
sandbox, and the supply chain, each paired with the file, refusal code, or test
that enforces it. The OpenSSF Best Practices audit, including the criteria this
repository does not yet meet, is
[`docs/openssf-best-practices.md`](docs/openssf-best-practices.md).

## Child process environment

Verdict spawns three kinds of child, and their environments differ on purpose.
Do not "fix" the inherited side: it is the documented local posture.

One rule holds for all of them: no child gets a home that resolves against the
directory it runs in, which can be the checkout under review. An unset or
relative `HOME` is replaced with the account's home from the user database, and a
relative XDG base directory, `GIT_CONFIG_GLOBAL`, or variable that moves a
credential or login store (`hostsandbox.RelocationVars`) is dropped; with no
home to give, the child does not
start (`internal/childenv`; the [manual](docs/manual.md#child-environment-what-inherits-what-is-explicit)
states the Windows rule). A syntactic guard in `internal/archtest` fails on a
process built without it. A repository's `.config/gh`, `.npmrc` or `.sigstore`
read as the operator's own through an unset or relative `HOME` is in scope.

- **Inherited: the fixed `gh` and `git` argv verdict itself issues** (fetch,
  post, triage, `doctor`, and the base-owned control reads). These run with
  the developer's environment because verdict is a local CLI acting for the
  operator: the calls must use the operator's existing `gh` auth and git
  configuration, and shadowing either would break the command rather than
  harden it. A `gh` spawn passes no environment, so the child inherits the
  parent's, under the home rule above (`internal/core/exec`). The host choice is not inherited: when the
  target names a host (a URL or `origin` target, `demo <url>`, and every
  `post`, which pins to its bundle's host), every `gh` and `glab` argv names it
  explicitly (`core.PinHostArgv`), so `GH_HOST` or `GITLAB_HOST` cannot redirect
  a call to another host's pull request; the one exception, a GitLab host on a
  non-default port that glab cannot pin, runs unpinned only when the
  environment provably names that exact host and port. A typed `<owner/repo> <pr>` read names
  no host and follows the CLI's default (`docs/manual.md` § Targets). A `git`
  call inherits the environment minus every `GIT_*` variable but a short list
  (transport and sign-in, where git finds its settings, names, logging), with
  hooks and fsmonitor off
  (`internal/gitcmd`). A syntactic guard in `internal/archtest` fails on a
  `git` argv spelled outside it — a `"git"` literal, a constant concatenation,
  a `sh`/`bash` script naming git — but not on a name computed at run time.
- **Default-deny allowlist: the agent-written `bash -c` verify command.**
  `verify` runs the agent's claimed proof (or deep-group `--command`) with a
  default-deny filtered slice of the caller's environment
  (`internal/core/verify/env.go`), never by inheriting `os.Environ()`
  unfiltered. Only baseline locale, terminal, shell, XDG, and toolchain
  variables (`PATH`, `HOME`, `LANG`, `LC_*`, `TERM`, `TMPDIR`, `TZ`, `CI`,
  `USER`, `LOGNAME`, `SHELL`, color flags, `XDG_*_HOME`, Go/C/Rust/JS/Python
  cache and home variables, plus Windows OS runtime variables on
  `GOOS=windows`) pass by default; any variable whose name matches
  `envsecret.IsSecret` (credential-shaped endings such as `*_TOKEN`,
  `*_SECRET`, `*_KEY`, `*_PASSWORD`, plus `AWS_ACCESS_KEY_ID` and
  `SSH_AUTH_SOCK`, including `LC_TOKEN`) is dropped even when it
  matches an allowlist prefix. An explicit opt-in keeps the named variable even
  when its name is secret-shaped. Operators opt additional variable names in with
  `--env-allowlist NAME[,NAME...]` or `.verdict/verify-env` (one variable name
  per line, `#` comments and blank lines ignored, read exclusively from the
  verified base-commit `controls` snapshot, checked against the bundle's current
  base, so an untrusted PR head cannot widen its own environment unless the
  operator passes `--allow-head-controls`, which reads the worktree instead). Dropped variable names — never values — are reported in
  sorted order in `warnings[]`, and the full parent snapshot remains the
  redaction list for `verifiedTail` in `patch.json`.

- **Built from nothing: a process extension.** It gets `PATH` set to the system
  directories, `HOME`, `TMPDIR`, `TMP`, `TEMP`, and `XDG_CACHE_HOME` inside its
  private run directory, and `LC_ALL`. No variable of the operator's is passed,
  and there is no opt-in. The parent environment is read only to find relocated
  credential files to deny and values to redact.

The hermetic counterpart for tests is `internal/testenv`: every harness that
spawns `git`, `gh`, or the verdict binary builds its child environment there.
It drops secret-shaped variables (`*_TOKEN`, `*_KEY`, `*_SECRET`, `AWS_*`),
harness knobs (`REVIEW_*`, `GH_*`, `GITHUB_*`, `GIT_CONFIG_*`), and git's own
location variables (`GIT_DIR` and friends, which git exports to hooks), then
pins git's configuration and identity, so a test never inherits the runner's
environment. Each git-running package's `TestMain` applies the same scrub to
the process, so a suite launched from a hook writes only to its fixtures.
Production inherits the operator's, tests never do — both are deliberate.

## Ground rules

No auto-updater phones home by design, and `GH_TOKEN` never leaves
the operator's machine — please do not test with tokens or private data
you do not own, and do not probe live infrastructure beyond a minimal
proof of concept. Local file scope: `verdict` opens only files it is
explicitly handed (bundle inputs, `VERDICT_USAGE`, settings, stores it
owns); it never discovers or opens other tools' transcripts, logs, or
config directories.
