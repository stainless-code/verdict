package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	iofs "io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/childenv"
	initcore "github.com/stainless-code/verdict/internal/core/init"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	modulePath  = "github.com/stainless-code/verdict"
	catalogPath = modulePath + "/internal/agentcatalog"
	catalogName = "the agent catalog"
	renderAgent = "claude"
	waitDelay   = 10 * time.Second
)

// hole stands for the part of a string that is known only at run time.
const hole = "\x00"

var errNoText = errors.New("no such text any more")

// textRoots hold the prose people read or run: the README, which is also the
// npm page, the clients' own pages, the docs and their site, the installers,
// the schemas, the Procedure, the skill and the npm shim. A pattern takes in
// what is added later.
var textRoots = []string{
	"*.md",
	"*.sh",
	"*.ps1",
	"package.json",
	"clients/*/README.md",
	"clients/*/package.json",
	"docs",
	"apps/docs/*.ts",
	"apps/docs/components",
	"apps/docs/content",
	"apps/docs/pages",
	"apps/docs/public",
	"apps/docs/skills",
	"examples",
	"procedure",
	"schemas",
	"skills/verdict",
	"scripts/npm-shim",
}

const (
	exampleHost     = "an example host"
	metadataExample = "the cloud metadata address, in a rule about it"
	citationPattern = "a citation pattern that SOURCES.md spells out"
	apiBase         = "a base that a program completes"
	signer          = "a name in a release's signature, which cosign compares"
	fileFormat      = "the first line of a Git LFS pointer, which programs compare"
)

// notAsked are the addresses in that text that lead nowhere on purpose, or
// that only a program completes. TestEveryExceptionIsStillPrinted drops an
// entry once nothing prints it.
var notAsked = map[string]string{
	"http://169.254.169.254/": metadataExample,
	"http://host/x":           exampleHost,
	"https://host":            exampleHost,
	"https://host/path":       exampleHost,
	"https://api-security.owasp.org/editions/2023/en/":                                        citationPattern,
	"https://cheatsheetseries.owasp.org/cheatsheets/P_Cheat_Sheet.html":                       citationPattern,
	"https://cwe.mitre.org/data/definitions/N.html":                                           citationPattern,
	"https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/P.html":                citationPattern,
	"https://docs.python.org/3/library/P.html":                                                citationPattern,
	"https://github.com/P":                                                                    citationPattern,
	"https://go.dev/doc/P":                                                                    citationPattern,
	"https://nodejs.org/api/P.html":                                                           citationPattern,
	"https://pkg.go.dev/P":                                                                    citationPattern,
	"https://www.rfc-editor.org/rfc/rfcN.html":                                                citationPattern,
	"https://github.com/stainless-code/verdict/releases/download":                             apiBase,
	"https://api.bitbucket.org/2.0":                                                           apiBase,
	"https://git-lfs.github.com/spec/":                                                        fileFormat,
	"https://token.actions.githubusercontent.com":                                             signer,
	"https://github.com/stainless-code/verdict/.github/workflows/release.yml@refs/heads/main": signer,
}

// exampleAddress matches the hosts set aside for examples (RFC 2606 and 6761)
// and the owners our own examples use.
var exampleAddress = regexp.MustCompile(
	`^https?://(([^/]*\.)?(example|invalid|test)(:\d+)?|([^/]*\.)?example\.(com|org|net)|` +
		`localhost(:\d+)?|github\.com/(acme|owner|OWNER))(/|$)`)

// history is the changelog, which keeps the addresses of its day.
const history = "CHANGELOG.md"

// formatVerb is what a printed template leaves to fill in, unlike the `%20` of
// an escaped address.
var formatVerb = regexp.MustCompile(`%(\[|[a-zA-Z]($|[^0-9a-fA-F]))`)

var usesLine = regexp.MustCompile(`(?m)^.*uses:.*$`)

var webAddress = regexp.MustCompile("https?://[^\\s\"'`<>|\\\\)\\]}" + hole + "]+")

type address struct {
	url    string
	places []string
}

type collector struct {
	places map[string][]string
}

func collect(ctx context.Context, root string) ([]address, error) {
	c := &collector{places: map[string][]string{}}
	for _, step := range []func() error{
		func() error { return c.text(root) },
		func() error { return c.binary(ctx, root) },
		c.workflows,
	} {
		if err := step(); err != nil {
			return nil, err
		}
	}
	c.installs()
	found := make([]address, 0, len(c.places))
	for _, url := range slices.Sorted(maps.Keys(c.places)) {
		if _, skip := notAsked[url]; !skip {
			found = append(found, address{url: url, places: c.places[url]})
		}
	}
	return found, nil
}

func (c *collector) add(text, place string) {
	for _, span := range webAddress.FindAllStringIndex(text, -1) {
		url, ok := wholeAddress(text[span[0]:span[1]], text[span[1]:])
		if ok && !slices.Contains(c.places[url], place) {
			c.places[url] = append(c.places[url], place)
		}
	}
}

// wholeAddress trims the sentence around a match and drops its fragment. It
// reports false for a pattern such as `https://github.com/<owner>`, which
// names no page.
func wholeAddress(match, rest string) (string, bool) {
	if slices.ContainsFunc([]string{"<", hole, `\.`}, func(open string) bool { return strings.HasPrefix(rest, open) }) ||
		strings.ContainsAny(match, "{$*…[(") || formatVerb.MatchString(match) || exampleAddress.MatchString(match) {
		return "", false
	}
	match, _, _ = strings.Cut(match, "#")
	match = strings.TrimRight(match, ".,:;!?")
	_, host, _ := strings.Cut(match, "://")
	return match, host != ""
}

func (c *collector) text(root string) error {
	for _, name := range textRoots {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(name)))
		if len(matches) == 0 {
			err = cmp.Or(err, errNoText)
		}
		for _, match := range matches {
			err = cmp.Or(err, c.textBelow(root, match))
		}
		if err != nil {
			return jq.Sealed("read "+name, err)
		}
	}
	return nil
}

func (c *collector) textBelow(root, path string) error {
	files, err := proseFiles(path)
	for _, file := range files {
		err = cmp.Or(err, c.textFile(root, file))
	}
	if err != nil {
		return jq.Sealed("read "+path, err)
	}
	return nil
}

// proseFiles lists the files at or below path. The packs' eval cases are left
// out: they hold code to review, not text to follow.
func proseFiles(path string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(path, func(path string, entry iofs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && entry.Name() == "evals":
			return filepath.SkipDir
		case entry.Type().IsRegular() && entry.Name() != history:
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		return nil, jq.Sealed("list "+path, err)
	}
	return out, nil
}

func (c *collector) textFile(root, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return jq.Sealed("read "+path, err)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return jq.Sealed("name "+path, err)
	}
	c.add(string(raw), filepath.ToSlash(rel))
	return nil
}

// binary reads the string literals of every package the shipped binary links.
// The agent catalog is left out: it cites a source for each fact it holds, and
// those citations are never printed. installs adds what is.
func (c *collector) binary(ctx context.Context, root string) error {
	out, err := linkedPackages(ctx, root)
	if err != nil {
		return err
	}
	for line := range strings.Lines(out) {
		pkg, dir, _ := strings.Cut(strings.TrimSpace(line), "\t")
		rel, own := strings.CutPrefix(pkg, modulePath+"/")
		if !own || pkg == catalogPath {
			continue
		}
		if err := c.goPackage(dir, rel); err != nil {
			return err
		}
	}
	return nil
}

func linkedPackages(ctx context.Context, root string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-deps", "-f", "{{.ImportPath}}\t{{.Dir}}", "./cmd/verdict")
	cmd.Dir = root
	cmd.WaitDelay = waitDelay
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := childenv.Apply(cmd); err != nil {
		return "", jq.Sealed("go list", err)
	}
	out, err := cmd.Output()
	if err != nil {
		return "", jq.Sealed("go list: "+stderr.String(), err)
	}
	return string(out), nil
}

func (c *collector) goPackage(dir, rel string) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return jq.Sealed("list "+rel, err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return jq.Sealed("parse "+path, err)
		}
		c.goFile(file, rel+"/"+filepath.Base(path))
	}
	return nil
}

func (c *collector) goFile(node ast.Node, place string) {
	ast.Inspect(node, func(node ast.Node) bool {
		expr, ok := node.(ast.Expr)
		if !ok {
			return true
		}
		text, ok := constantText(expr)
		if !ok {
			return true
		}
		c.add(text, place)
		for _, part := range unknownParts(expr) {
			c.goFile(part, place)
		}
		return false
	})
}

// unknownParts are the operands of a sum that constantText marks with a hole.
// A call among them may hold an address of its own.
func unknownParts(expr ast.Expr) []ast.Expr {
	sum, ok := expr.(*ast.BinaryExpr)
	if !ok {
		return nil
	}
	var parts []ast.Expr
	for _, side := range []ast.Expr{sum.X, sum.Y} {
		if _, known := constantText(side); !known {
			parts = append(parts, side)
			continue
		}
		parts = append(parts, unknownParts(side)...)
	}
	return parts
}

// constantText joins the literals of one string expression and marks what is
// known only at run time with a hole. It reports false for any other
// expression.
func constantText(expr ast.Expr) (string, bool) {
	if lit, ok := expr.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		text, err := strconv.Unquote(lit.Value)
		return text, err == nil
	}
	sum, ok := expr.(*ast.BinaryExpr)
	if !ok || sum.Op != token.ADD {
		return "", false
	}
	left, leftOK := constantText(sum.X)
	right, rightOK := constantText(sum.Y)
	return orHole(left, leftOK) + orHole(right, rightOK), leftOK || rightOK
}

func orHole(text string, known bool) string {
	if known {
		return text
	}
	return hole
}

// workflows adds what `verdict init --ci` writes for each host. A `uses:` line
// names an action by commit, not a page.
func (c *collector) workflows() error {
	for _, host := range initcore.ProviderNames() {
		raw, ref := initcore.RenderWorkflow(host, renderAgent, "")
		if ref != nil {
			return jq.Sealed("render the "+host+" workflow", ref)
		}
		c.add(usesLine.ReplaceAllString(string(raw), ""), "verdict init --ci "+host)
	}
	return nil
}

func (c *collector) installs() {
	for _, row := range agentcatalog.All() {
		if row.Launch != nil {
			c.add(row.Launch.Install, catalogName+" ("+row.Name+")")
		}
	}
}
