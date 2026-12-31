#!/usr/bin/env bash

_verdict_verbs() {
  printf '%s\n' demo fetch post triage report next show verify doctor calibrate fetch-local run loop panel record adopt ingest fix check-tree ready pr-wait gate threads trend risk handoff index journal backtest learn pack extension init skill upgrade uninstall serve dashboard config drain acp lsp
}

_verdict_flags() { # $1 = verb
  case "$1" in
    demo) printf '%s\n' --agent --keep --timeout --allow-agent-tooling --allow-agent-shell --json;;
    loop) printf '%s\n' --agent --max-rounds --max-severity --max-cost-usd --timeout --output --fix-prompt --sandbox --sandbox-network-only --no-sandbox --allow-unsandboxed-review --allow-agent-tooling --allow-agent-shell --print --json --;;
    fetch) printf '%s\n' --base-sha --since --provider --context --spec --issue --evidence --ignore --no-default-excludes --preview --index --consent-over-budget --show-prompts --chunk --json;;
    post) printf '%s\n' --approve --request-changes --bind --force --review-file --summary --dry-run --require-coverage --min-severity --allow-secret-values --json;;
    triage) printf '%s\n' --sig --status --rationale --force --dry-run --json;;
    report) printf '%s\n' --html --root --status --kind --category --output --sarif --include-withheld --cost --risk --compare --policy --json;;
    next) printf '%s\n' --status --coverage --json;;
    show) printf '%s\n' --sig --json;;
    check-tree) printf '%s\n' --expect --json;;
    verify) printf '%s\n' --timeout --group --command --rerun --sandbox --sandbox-network-only --env-allowlist --json;;
    config) printf '%s\n' --explain --preview --file --json;;
    doctor) printf '%s\n' --provider --json;;
    calibrate) printf '%s\n' --reactions --reaction-reason --probe --judge --judge-file --json;;
    panel) printf '%s\n' --json;;
    record) printf '%s\n' --dry-run --strict --cost-names --require-coverage --json;;
    trend) printf '%s\n' --rules --overlap --incidents --resolution --json;;
    risk) printf '%s\n' --status --limit --json;;
    handoff) printf '%s\n' --min-severity --paths --format --json;;
    index) printf '%s\n' build status prune callers tests-for co-changed owners blast-radius --from --at --depth --limit --commits --since --min-count --symbol --pr --paths --json;;
    journal) printf '%s\n' --json;;
    backtest) printf '%s\n' mine replay score fixtures --since --until --run --agent --max-reviews --budget-usd --timeout --rounds --allow-agent-tooling --allow-agent-shell --fixture --recordings --json;;
    threads) printf '%s\n' --provider --thread --dry-run --json;;
    drain) printf '%s\n' --provider --max-threads --agent --timeout --allow-agent-tooling --allow-agent-shell --post --dry-run --json --;;
    fetch-local) printf '%s\n' --staged --range --base --stash --worktree --scan --context --spec --evidence --ignore --no-default-excludes --allow-head-controls --preview --index --consent-over-budget --show-prompts --chunk --json;;
    run) printf '%s\n' --agent --recipe --stage --timeout --finders --budget --rounds --print --resume --allow-shell --allow-unsandboxed-review --max-cost-usd --consent-over-budget --allow-agent-tooling --allow-agent-shell --require-coverage --json --;;
    learn) printf '%s\n' --propose --from-bundle --accept --reject --dry-run --pack --incident --sha --path --note --url --at --rule --scope --id --provenance --rigor --status --retire --restore --reason --json;;
    pack) printf '%s\n' list add sync test check --dir --json;;
    extension) printf '%s\n' test --json;;
    adopt) printf '%s\n' --from --json;;
    ingest) printf '%s\n' --from --json;;
    fix) printf '%s\n' --sig --all --selected --recipe --min-severity --verify-cmd --paths --test --commit --json;;
    pr-wait) printf '%s\n' --until --timeout --once --interval --json --provider ;;
    ready) printf '%s\n' --json --check --filter --wait-for --timeout;;
    gate) printf '%s\n' --max-severity --category --require-head --max-risk --live --coverage --json;;
    mcp) printf '%s\n' --read-only --agent --write --dry-run --json;;
    acp) printf '%s\n' --root --check --max-bundles --json;;
    dashboard) printf '%s\n' --root --once --tab --width --height --check --interval --sweep --no-watch --json;;
    lsp) printf '%s\n' --root --bundle --check --max-bundles --max-roots --interval --sweep --no-watch --read-only --json;;
    serve) printf '%s\n' --root --depth --max-visits --max-repos --rediscover --no-registry --host --port --token --check --max-bundles --interval --sweep --no-watch --read-only --embed-vscode --allow-post --json;;
    init) printf '%s\n' --preset --yes --force --json --ci --agent --key-secret --print --comment-trigger;;
    skill) printf '%s\n' show files status install uninstall --format --dir --detect --diff --agent --force --dry-run --json;;
    upgrade) printf '%s\n' --version --dry-run --json;;
    uninstall) printf '%s\n' --remove-path --dry-run --json;;
    *) return 0;;
  esac
}

_verdict_values() { # $1 = verb, $2 = flag
  case "$2" in
    --provider) printf '%s\n' github gitlab gitcafe forgejo bitbucket azure;;
    --check)
      case "$1" in
        dashboard) printf '%s\n' critical important informational;;
        *) return 0;;
      esac;;
    --kind) printf '%s\n' inline section all;;
    --tab) printf '%s\n' overview queue detail diff compare cost precision;;
    --agent)
      case "$1" in
        run | backtest) printf '%s\n' claude codex cursor opencode;;
        *) return 0;;
      esac;;
    --rigor)
      case "$1" in
        learn) printf '%s\n' said pointed walked ran reproduced;;
        *) return 0;;
      esac;;
    --approve) printf '%s\n' true false;;
    --preset) printf '%s\n' chill standard strict;;
    --ci) printf '%s\n' github forgejo gitlab;;
    --min-severity) printf '%s\n' critical important informational off;;
    --max-severity) printf '%s\n' critical important informational;;
    --live) printf '%s\n' auto strict skip;;
    --max-risk) printf '%s\n' low medium high critical;;
    --category) printf '%s\n' logic edge-case security performance accidental-commit style docs other;;
    --coverage)
      case "$1" in
        gate) printf '%s\n' require warn;;
        *) return 0;;
      esac;;
    --from)
      case "$1" in
        ingest) printf '%s\n' sarif;;
        *) return 0;;
      esac;;
    --status)
      case "$1" in
        triage) printf '%s\n' open addressed wont-fix false-positive deferred;;
        report) printf '%s\n' all open addressed deferred wont-fix false-positive;;
        *) printf '%s\n' open all;;
      esac;;
    *) return 0;;
  esac
}

_verdict_is_verb() {
  local w="$1" v
  while IFS= read -r v; do
    if [[ "$v" == "$w" ]]; then return 0; fi
  done <<<"$(_verdict_verbs)"
  return 1
}

_verdict_bash_complete() {
  local cur prev verb vals v
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev=""
  verb=""
  if [ "$COMP_CWORD" -ge 1 ]; then prev="${COMP_WORDS[COMP_CWORD-1]}"; fi
  if [ "$COMP_CWORD" -ge 2 ]; then verb="${COMP_WORDS[1]}"; fi
  if ! _verdict_is_verb "$verb"; then verb=""; fi
  if [[ -z "$verb" ]]; then
    while IFS= read -r v; do
      if [[ "$v" == "$cur"* ]]; then COMPREPLY+=("$v"); fi
    done <<<"$(_verdict_verbs)"
    return 0
  fi
  vals=$(_verdict_values "$verb" "$prev")
  if [[ -n "$vals" ]]; then
    while IFS= read -r v; do
      if [[ "$v" == "$cur"* ]]; then COMPREPLY+=("$v"); fi
    done <<<"$vals"
    return 0
  fi
  if [[ "$cur" == -* ]]; then
    while IFS= read -r v; do
      if [[ "$v" == "$cur"* ]]; then COMPREPLY+=("$v"); fi
    done <<<"$(_verdict_flags "$verb")"
    return 0
  fi
  if [[ "$COMP_CWORD" -eq 2 ]]; then
    while IFS= read -r v; do
      [[ "$v" == -* ]] && continue
      if [[ "$v" == "$cur"* ]]; then COMPREPLY+=("$v"); fi
    done <<<"$(_verdict_flags "$verb")"
    return 0
  fi
  return 0
}

_verdict_zsh_complete() {
  # words/CURRENT are provided by the zsh completion system at call time.
  # shellcheck disable=SC2154
  local cur="${words[CURRENT]}"
  # shellcheck disable=SC2154
  local prev="${words[CURRENT-1]}"
  # shellcheck disable=SC2154
  local verb="${words[2]}"
  local vals v
  if ! _verdict_is_verb "$verb"; then verb=""; fi
  if [[ -z "$verb" ]]; then
    while IFS= read -r v; do
      case "$v" in "$cur"*) compadd -- "$v";; esac
    done <<<"$(_verdict_verbs)"
    return 0
  fi
  vals=$(_verdict_values "$verb" "$prev")
  if [[ -n "$vals" ]]; then
    while IFS= read -r v; do
      case "$v" in "$cur"*) compadd -- "$v";; esac
    done <<<"$vals"
    return 0
  fi
  if [[ "$cur" == -* ]]; then
    while IFS= read -r v; do
      case "$v" in "$cur"*) compadd -- "$v";; esac
    done <<<"$(_verdict_flags "$verb")"
    return 0
  fi
  if [[ "$CURRENT" -eq 3 ]]; then
    while IFS= read -r v; do
      [[ "$v" == -* ]] && continue
      case "$v" in "$cur"*) compadd -- "$v";; esac
    done <<<"$(_verdict_flags "$verb")"
    return 0
  fi
  return 0
}

if [[ -n "${BASH_VERSION:-}" ]]; then
  complete -F _verdict_bash_complete verdict 2>/dev/null || true
elif [[ -n "${ZSH_VERSION:-}" ]]; then
  compdef _verdict_zsh_complete verdict 2>/dev/null || true
fi
