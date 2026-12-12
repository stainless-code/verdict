package archtest

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

var mcpOmittedVerbs = map[string]string{
	"panel":     "CLI-only invoker dispatch contract (STA-91)",
	"mcp":       "the MCP transport entry point itself",
	"acp":       "the ACP transport entry point itself, like mcp",
	"lsp":       "the LSP transport entry point itself, like acp",
	"dashboard": "its product is a terminal session; the MCP query tools already expose the same reads",
	"skill":     "distribution surface (pkg/verdict/doc.go)",
	"uninstall": "distribution surface (pkg/verdict/doc.go)",
	"upgrade":   "distribution surface (pkg/verdict/doc.go)",
	"gate":      "a CI exit code, not a tool an agent should act on",
	"run":       "launches the operator's finder topology; MCP consumes evidence only",
	"demo":      "spawns the operator's own agent CLI for a first-run impression: a tool call would launch unpriced local work",
	"loop":      "spawns the operator's agent for review and fix rounds in the working tree: a tool call would launch unpriced local work",
	"drain":     "writes a local plan and may launch the operator's agent, so a tool call would start unpriced local work",
	"backtest":  "mining is free, but replay will spend on model runs: the CLI owns both",
	"serve":     "the MCP surface already exposes the same reads as tools; a tool that binds a listener starts a transport from a transport",
	"extension": "launches the operator's external program: the CLI owns it",
}

var sdkOmittedVerbs = map[string]string{
	"panel":     "CLI-only invoker dispatch contract (STA-91)",
	"mcp":       "the MCP transport entry point itself",
	"acp":       "the ACP transport entry point itself, like mcp",
	"lsp":       "its product is a stdio session an editor drives, not review data",
	"dashboard": "its product is a terminal session a person drives, not review data",
	"skill":     "distribution surface (pkg/verdict/doc.go)",
	"uninstall": "distribution surface (pkg/verdict/doc.go)",
	"upgrade":   "distribution surface (pkg/verdict/doc.go)",
	"run":       "a process launcher, not review data: the CLI owns it (see --print)",
	"demo":      "a process launcher with a temp-directory lifecycle, not review data: the CLI owns it",
	"loop":      "an agent launcher that edits the working tree, not review data: the CLI owns it (see --print)",
	"drain":     "a local plan and agent launcher, not review data: the CLI owns it",
	"backtest":  "replay will spend on model runs; the CLI owns the spend boundary",
	"serve":     "its product is HTTP; a method that blocks on a listener is not a client call",
	"extension": "launches the operator's external program: the CLI owns it",
}

var sdkGaps = map[string]string{}

var tsMethod = regexp.MustCompile(`^ {2}([a-z][A-Za-z0-9]*)(<[^>]*>)?\(`)

const tsRunEscapeHatch = "run"

type surfaceVerbs struct {
	cli []string
	mcp []string
	sdk []string
	ts  []string
}

func readSurfaceVerbs(t *testing.T) surfaceVerbs {
	t.Helper()
	root := moduleRoot(t)
	return surfaceVerbs{
		cli: cliVerbs(t, root),
		mcp: mcpToolNames(t, root),
		sdk: sdkVerbs(t, root),
		ts:  tsClientVerbs(t, root),
	}
}

var mcpQuerySurface = map[string]string{
	"query-bundles":  "dashboard bundle listing over the shared query layer (no CLI verb)",
	"query-findings": "dashboard finding listing over the shared query layer (no CLI verb)",
	"query-finding":  "dashboard single-finding read over the shared query layer (no CLI verb)",
	"query-copy":     "dashboard copy prompt over the shared query layer (no CLI verb)",
	"query-cost":     "dashboard cost rollup over the shared query layer (no CLI verb)",
	"query-health":   "dashboard health over the shared query layer (no CLI verb)",
}

func TestSurfaceParityCLI(t *testing.T) {
	t.Parallel()
	verbs := readSurfaceVerbs(t)
	checkUnique(t, "cli verb", verbs.cli)
	if len(verbs.cli) < 10 {
		t.Errorf("cli synopsis lists %d verbs; the usage line did not parse", len(verbs.cli))
	}
	checkSubset(t, "mcp tool", without(verbs.mcp, names(mcpQuerySurface)), "cli verb", verbs.cli)
	checkIncludes(t, "mcp surface", verbs.mcp, "cli verb", without(verbs.cli, names(mcpOmittedVerbs)))
}

func TestSurfaceParitySDK(t *testing.T) {
	t.Parallel()
	verbs := readSurfaceVerbs(t)
	checkUnique(t, "sdk method", verbs.sdk)
	checkSubset(t, "sdk method", verbs.sdk, "cli verb", verbs.cli)
	want := without(verbs.cli, names(sdkOmittedVerbs), names(sdkGaps))
	checkIncludes(t, "pkg/verdict surface", verbs.sdk, "cli verb", want)
}

func TestSurfaceParityTS(t *testing.T) {
	t.Parallel()
	verbs := readSurfaceVerbs(t)
	checkUnique(t, "ts method", verbs.ts)
	checkSubset(t, "ts method", verbs.ts, "sdk method", verbs.sdk)
	checkIncludes(t, "TypeScript client", verbs.ts, "sdk method", verbs.sdk)
}

func TestSurfaceParityAllowlistsStayHonest(t *testing.T) {
	t.Parallel()
	verbs := readSurfaceVerbs(t)
	checkSubset(t, "mcp-omitted verb", names(mcpOmittedVerbs), "cli verb", verbs.cli)
	checkSubset(t, "mcp query tool", names(mcpQuerySurface), "mcp tool", verbs.mcp)
	for _, verb := range names(mcpQuerySurface) {
		if slices.Contains(verbs.cli, verb) {
			t.Errorf("mcp query tool %q has a CLI twin; it should leave the query surface", verb)
		}
	}
	checkSubset(t, "sdk-omitted verb", names(sdkOmittedVerbs), "cli verb", verbs.cli)
	checkSubset(t, "sdk gap", names(sdkGaps), "cli verb", verbs.cli)
	checkMcpOmissions(t, &verbs)
	checkSDKOmissions(t, &verbs)
}

func checkMcpOmissions(t *testing.T, verbs *surfaceVerbs) {
	t.Helper()
	for _, verb := range names(mcpOmittedVerbs) {
		if slices.Contains(verbs.mcp, verb) {
			t.Errorf("verb %q is omitted from MCP but the MCP surface exposes it", verb)
		}
	}
}

func checkSDKOmissions(t *testing.T, verbs *surfaceVerbs) {
	t.Helper()
	for _, verb := range names(sdkOmittedVerbs) {
		if slices.Contains(verbs.sdk, verb) || slices.Contains(verbs.ts, verb) {
			t.Errorf("verb %q is omitted from the SDK but a client exposes it", verb)
		}
	}
	for _, verb := range names(sdkGaps) {
		if slices.Contains(verbs.sdk, verb) {
			t.Errorf("sdk gap %q is stale: pkg/verdict now exposes it", verb)
		}
	}
}

func cliVerbs(t *testing.T, root string) []string {
	t.Helper()
	path := filepath.Join(root, "cmd", "verdict", "usage.go")
	line, ok := strings.CutPrefix(functionStrings(t, path, "usageText"), "usage: verdict ")
	if !ok {
		t.Fatalf("%s: usage synopsis does not start with \"usage: verdict \"", path)
	}
	verbs, ok := strings.CutSuffix(firstLine(line), " [opts]")
	if !ok {
		t.Fatalf("%s: usage synopsis does not end with \" [opts]\"", path)
	}
	return strings.Split(verbs, "|")
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

func functionStrings(t *testing.T, path, name string) string {
	t.Helper()
	var out strings.Builder
	ast.Inspect(functionDecl(t, path, name).Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok {
			if value, ok := stringLiteral(lit); ok {
				out.WriteString(value)
			}
		}
		return true
	})
	return out.String()
}

func functionDecl(t *testing.T, path, name string) *ast.FuncDecl {
	t.Helper()
	file := parseGo(t, path)
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == name {
			return fn
		}
	}
	t.Fatalf("%s: no func %s", path, name)
	return nil
}

func parseGo(t *testing.T, path string) *ast.File {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return file
}

func mcpToolNames(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	file := parseGo(t, filepath.Join(root, "internal", "mcp", "tools.go"))
	ast.Inspect(file, func(n ast.Node) bool {
		if name, ok := toolName(n); ok {
			names = append(names, strings.ReplaceAll(name, "_", "-"))
		}
		return true
	})
	if len(names) == 0 {
		t.Fatal("internal/mcp/tools.go declares no tool names")
	}
	return names
}

func toolName(n ast.Node) (string, bool) {
	field, ok := n.(*ast.KeyValueExpr)
	if !ok || !isNameField(field.Key) {
		return "", false
	}
	return stringLiteral(field.Value)
}

func isNameField(key ast.Expr) bool {
	ident, ok := key.(*ast.Ident)
	return ok && ident.Name == "name"
}

func sdkVerbs(t *testing.T, root string) []string {
	t.Helper()
	var verbs []string
	for _, decl := range parseGo(t, filepath.Join(root, "pkg", "verdict", "verbs.go")).Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && isVerbMethod(fn) {
			verbs = append(verbs, kebabCase(fn.Name.Name))
		}
	}
	if len(verbs) == 0 {
		t.Fatal("pkg/verdict/verbs.go declares no verb methods")
	}
	return verbs
}

func isVerbMethod(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 || !isClientReceiver(fn.Recv.List[0].Type) {
		return false
	}
	params := fn.Type.Params.List
	if len(params) == 0 || len(params[0].Names) == 0 {
		return false
	}
	return isContextType(params[0].Type)
}

func isClientReceiver(expr ast.Expr) bool {
	star, ok := expr.(*ast.StarExpr)
	if !ok {
		return false
	}
	ident, ok := star.X.(*ast.Ident)
	return ok && ident.Name == "Client"
}

func isContextType(expr ast.Expr) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "context" && selector.Sel.Name == "Context"
}

func tsClientVerbs(t *testing.T, root string) []string {
	t.Helper()
	path := filepath.Join(root, "clients", "ts", "src", "client.ts")
	var verbs []string
	for _, line := range interfaceBody(t, path, "export interface VerdictClient {") {
		if name, ok := tsVerbMethod(line); ok {
			verbs = append(verbs, kebabCase(name))
		}
	}
	if len(verbs) == 0 {
		t.Fatalf("%s: VerdictClient declares no verb methods", path)
	}
	return verbs
}

func interfaceBody(t *testing.T, path, header string) []string {
	t.Helper()
	lines := readLines(t, path)
	start := slices.Index(lines, header)
	if start < 0 {
		t.Fatalf("%s: no %q interface", path, header)
	}
	for i, line := range lines[start+1:] {
		if line == "}" {
			return lines[start+1 : start+1+i]
		}
	}
	t.Fatalf("%s: interface %q is unterminated", path, header)
	return nil
}

func tsVerbMethod(line string) (string, bool) {
	match := tsMethod.FindStringSubmatch(line)
	if match == nil || match[1] == tsRunEscapeHatch {
		return "", false
	}
	return match[1], true
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(raw), "\n")
}

func kebabCase(name string) string {
	var out strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) {
			if kebabBoundary(name, i) {
				out.WriteByte('-')
			}
			r = unicode.ToLower(r)
		}
		out.WriteRune(r)
	}
	return out.String()
}

func kebabBoundary(name string, i int) bool {
	if i == 0 {
		return false
	}
	if !unicode.IsUpper(rune(name[i-1])) {
		return true
	}
	return i+1 < len(name) && unicode.IsLower(rune(name[i+1]))
}

func names(set map[string]string) []string {
	return slices.Sorted(maps.Keys(set))
}

func without(have []string, drops ...[]string) []string {
	var kept []string
	for _, name := range have {
		if !slices.ContainsFunc(drops, func(drop []string) bool { return slices.Contains(drop, name) }) {
			kept = append(kept, name)
		}
	}
	return kept
}

func checkIncludes(t *testing.T, haveName string, have []string, wantKind string, want []string) {
	t.Helper()
	for _, name := range want {
		if !slices.Contains(have, name) {
			t.Errorf("%s %q is missing from the %s", wantKind, name, haveName)
		}
	}
}

func checkSubset(t *testing.T, haveKind string, have []string, wantKind string, want []string) {
	t.Helper()
	if len(want) == 0 {
		t.Fatalf("no %s to compare against; the guard would pass vacuously", wantKind)
	}
	for _, name := range have {
		if !slices.Contains(want, name) {
			t.Errorf("%s %q is not a %s", haveKind, name, wantKind)
		}
	}
}

func checkUnique(t *testing.T, kind string, list []string) {
	t.Helper()
	seen := make(map[string]bool, len(list))
	for _, name := range list {
		if seen[name] {
			t.Errorf("%s %q is declared more than once", kind, name)
			continue
		}
		seen[name] = true
	}
}

func TestVerifySandboxReachesEveryTypedSurface(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	if !structHasBoolField(t, filepath.Join(root, "internal", "core", "verify", "api.go"), "Request", "Sandbox") {
		t.Error("verifycore.Request lost its Sandbox field")
	}
	if !structHasBoolField(t, filepath.Join(root, "pkg", "verdict", "verbs.go"), "VerifyRequest", "Sandbox") {
		t.Error("pkg/verdict.VerifyRequest lost its Sandbox field")
	}
	cli := readSource(t, filepath.Join(root, "internal", "verify", "verify.go"))
	if !strings.Contains(cli, `case "--sandbox":`) {
		t.Error("the verify adapter no longer parses --sandbox")
	}
	mcp := readSource(t, filepath.Join(root, "internal", "mcp", "requests.go"))
	if !strings.Contains(mcp, `a.boolean("sandbox"`) {
		t.Error("the MCP verify decoder no longer reads sandbox")
	}
	if !mcpSchemaHasBoolean(t, filepath.Join(root, "internal", "mcp", "testdata", "tools_list_default.jsonl"), "verify", "sandbox") {
		t.Error("the published MCP verify schema lost its sandbox boolean")
	}
}

func TestVerifySandboxNetworkOnlyReachesEveryTypedSurface(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	if !structHasBoolField(t, filepath.Join(root, "internal", "core", "verify", "api.go"), "Request", "SandboxNetworkOnly") {
		t.Error("verifycore.Request lost its SandboxNetworkOnly field")
	}
	if !structHasBoolField(t, filepath.Join(root, "pkg", "verdict", "verbs.go"), "VerifyRequest", "SandboxNetworkOnly") {
		t.Error("pkg/verdict.VerifyRequest lost its SandboxNetworkOnly field")
	}
	if !structHasStringField(t, filepath.Join(root, "pkg", "verdict", "verbs.go"), "VerifyResponse", "SandboxMechanism") {
		t.Error("pkg/verdict.VerifyResponse lost its SandboxMechanism field")
	}
	cli := readSource(t, filepath.Join(root, "internal", "verify", "verify.go"))
	if !strings.Contains(cli, `case "--sandbox-network-only":`) {
		t.Error("the verify adapter no longer parses --sandbox-network-only")
	}
	mcp := readSource(t, filepath.Join(root, "internal", "mcp", "requests.go"))
	if !strings.Contains(mcp, `a.boolean("sandboxNetworkOnly"`) {
		t.Error("the MCP verify decoder no longer reads sandboxNetworkOnly")
	}
	if !mcpSchemaHasBoolean(t, filepath.Join(root, "internal", "mcp", "testdata", "tools_list_default.jsonl"), "verify", "sandboxNetworkOnly") {
		t.Error("the published MCP verify schema lost its sandboxNetworkOnly boolean")
	}
}

func structHasStringField(t *testing.T, path, typeName, field string) bool {
	t.Helper()
	st := declaredStruct(t, path, typeName)
	if st == nil {
		return false
	}
	for _, f := range st.Fields.List {
		ident, ok := f.Type.(*ast.Ident)
		if ok && ident.Name == "string" && len(f.Names) == 1 && f.Names[0].Name == field {
			return true
		}
	}
	return false
}

func structHasBoolField(t *testing.T, path, typeName, field string) bool {
	t.Helper()
	st := declaredStruct(t, path, typeName)
	if st == nil {
		return false
	}
	for _, f := range st.Fields.List {
		if isBoolField(f, field) {
			return true
		}
	}
	return false
}

func declaredStruct(t *testing.T, path, typeName string) *ast.StructType {
	t.Helper()
	ts := findTypeSpec(t, path, typeName)
	if ts == nil {
		return nil
	}
	st, ok := ts.Type.(*ast.StructType)
	if !ok {
		return nil
	}
	return st
}

func findTypeSpec(t *testing.T, path, typeName string) *ast.TypeSpec {
	t.Helper()
	var found *ast.TypeSpec
	ast.Inspect(parseGo(t, path), func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if ok && ts.Name.Name == typeName {
			found = ts
			return false
		}
		return true
	})
	return found
}

func isBoolField(f *ast.Field, name string) bool {
	if len(f.Names) != 1 || f.Names[0].Name != name {
		return false
	}
	ident, ok := f.Type.(*ast.Ident)
	return ok && ident.Name == "bool"
}

func readSource(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCompletionTableCoversUsageFlags(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	documented := usageFlagSets(t, functionStrings(t, filepath.Join(root, "cmd", "verdict", "usage.go"), "usageText"))
	offered := completionFlagSets(t, readSource(t, filepath.Join(root, "scripts", "verdict-complete.sh")))
	if len(documented) < 10 || len(offered) < 10 {
		t.Fatalf("parsed %d usage verbs and %d completion arms; the guard would pass vacuously",
			len(documented), len(offered))
	}
	for _, verb := range slices.Sorted(maps.Keys(documented)) {
		checkCompletionVerb(t, verb, documented[verb], offered[verb])
	}
}

func checkCompletionVerb(t *testing.T, verb string, documented, offered map[string]bool) {
	t.Helper()
	for _, flag := range slices.Sorted(maps.Keys(documented)) {
		if !offered[flag] {
			t.Errorf("verb %q documents %s but its completion row does not offer it", verb, flag)
		}
	}
}

func usageFlagSets(t *testing.T, usage string) map[string]map[string]bool {
	t.Helper()
	lines := strings.Split(usage, "\n")
	known := usageVerbs(lines[0])
	out := make(map[string]map[string]bool)
	for i := 0; i < len(lines); i++ {
		verb, ok := synopsisVerb(lines[i], known)
		if !ok {
			continue
		}
		i = collectSynopsisFlags(lines, i, verb, out)
	}
	return out
}

func usageVerbs(header string) map[string]bool {
	verbs := strings.Split(strings.TrimSuffix(strings.TrimPrefix(header, "usage: verdict "), " [opts]"), "|")
	known := make(map[string]bool, len(verbs))
	for _, verb := range verbs {
		known[verb] = true
	}
	return known
}

func collectSynopsisFlags(lines []string, start int, verb string, out map[string]map[string]bool) int {
	if out[verb] == nil {
		out[verb] = make(map[string]bool)
	}
	i := start
	for {
		for _, flag := range usageFlagToken.FindAllString(lines[i], -1) {
			out[verb][flag] = true
		}
		if i+1 >= len(lines) || !synopsisContinuation(lines[i+1]) {
			return i
		}
		i++
	}
}

func synopsisVerb(line string, known map[string]bool) (string, bool) {
	rest, ok := strings.CutPrefix(line, "  ")
	if !ok || strings.HasPrefix(rest, " ") {
		return "", false
	}
	verb, _, _ := strings.Cut(rest, " ")
	return verb, known[verb]
}

func synopsisContinuation(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	return len(line)-len(strings.TrimLeft(line, " ")) >= 5 ||
		strings.HasPrefix(line, "[") || strings.HasPrefix(line, "-")
}

func completionFlagSets(t *testing.T, script string) map[string]map[string]bool {
	t.Helper()
	out := make(map[string]map[string]bool)
	for line := range strings.SplitSeq(completionTable(t, script), "\n") {
		addCompletionArm(line, out)
	}
	return out
}

func completionTable(t *testing.T, script string) string {
	t.Helper()
	start := strings.Index(script, "_verdict_flags() {")
	end := strings.Index(script, "_verdict_values() {")
	if start < 0 || end < start {
		t.Fatalf("scripts/verdict-complete.sh: cannot locate the _verdict_flags table")
	}
	return script[start:end]
}

func addCompletionArm(line string, out map[string]map[string]bool) {
	arm := completionArm.FindStringSubmatch(line)
	if arm == nil {
		return
	}
	flags := make(map[string]bool)
	for _, flag := range usageFlagToken.FindAllString(line, -1) {
		flags[flag] = true
	}
	for verb := range strings.SplitSeq(arm[1], "|") {
		out[verb] = flags
	}
}

var (
	usageFlagToken = regexp.MustCompile(`--[a-z0-9][a-z0-9-]*`)
	completionArm  = regexp.MustCompile(`^\s*([a-z][a-z0-9|-]*)\)`)
)

func mcpSchemaHasBoolean(t *testing.T, path, tool, property string) bool {
	t.Helper()
	var frame struct {
		Result struct {
			Tools []struct { //nolint:govet // decode-only shape for the checked-in snapshot
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(readSource(t, path)), &frame); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	for _, candidate := range frame.Result.Tools {
		if candidate.Name != tool {
			continue
		}
		prop, ok := candidate.InputSchema.Properties[property]
		return ok && prop.Type == "boolean"
	}
	t.Fatalf("%s: no %q tool", path, tool)
	return false
}
