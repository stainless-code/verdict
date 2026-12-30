package initcore

import (
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// oldChoices is what a CI file that is already there says about its agent, its
// key and its comment trigger. It is only ever shown, as the command that
// repeats it: init writes what its flags say. What the file does not say in one
// clear way stays unknown.
type oldChoices struct {
	agent, key string
	// unclear says why key is not known.
	unclear string
	// secrets are all names the place that runs the agent reads.
	secrets []string
	trigger bool
}

const (
	keyAgentLine = "VERDICT_AGENT"
	ciGitLab     = "gitlab"

	whyNoStep    = "it finds no single step that runs the agent"
	whyNoCommand = "the head of the file has no command to compare the step with"
	whyDiffers   = "the step does not name the one secret that the command in the head of the file names"
)

func readOldChoices(ci, body string) oldChoices {
	lines := linesOf(body)
	old := oldChoices{trigger: ci == ciGitHub && slices.ContainsFunc(lines, func(line string) bool {
		return strings.Contains(uncommented(line), "issue_comment")
	})}
	named := valuesOf(lines, keyAgentLine)
	if len(named) != 1 {
		return old
	}
	row, ok := agentcatalog.Lookup(named[0])
	if !ok || row.Launch == nil {
		return old
	}
	old.agent = row.Name
	old.key, old.secrets, old.unclear = oldKey(ci, lines, row)
	return old
}

func linesOf(body string) []string {
	return strings.Split(strings.ReplaceAll(body, "\r\n", newlineStr), newlineStr)
}

// oldKey names the agent's secret only when two places say the same: the
// command in the head of the file, and the step that runs the agent, which may
// read nothing beside it. A wrong name would hand the agent another secret.
func oldKey(ci string, lines []string, row agentcatalog.Agent) (key string, secrets []string, unclear string) {
	place, found := agentPlace(ci, lines)
	if !found {
		return "", nil, whyNoStep
	}
	secrets = secretsIn(ci, place)
	spec, found := headCommand(ci, lines)
	if !found || spec.Agent != row.Name {
		return "", secrets, whyNoCommand
	}
	key = firstNonEmpty(spec.KeySecret, row.Launch.KeyEnv)
	outside := len(valuesOf(lines, firstNonEmpty(row.Launch.KeyEnv, key))) > len(valuesOf(place, firstNonEmpty(row.Launch.KeyEnv, key)))
	if outside || !slices.Equal(secrets, writtenSecrets(spec)) {
		return "", secrets, whyDiffers
	}
	return key, secrets, ""
}

// headCommand is the command init wrote into the head of the file, which tells
// its agent and its secret.
func headCommand(ci string, lines []string) (WorkflowSpec, bool) {
	var found [][]string
	for _, line := range lines {
		comment, isComment := strings.CutPrefix(strings.TrimSpace(line), "#")
		if !isComment && strings.TrimSpace(line) != "" {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(comment)+" ", "verdict init --ci "+ci+" ") {
			found = append(found, strings.Fields(comment))
		}
	}
	if len(found) != 1 {
		return WorkflowSpec{}, false
	}
	return WorkflowSpec{
		CI: ci, Agent: firstNonEmpty(wordAfter(found[0], flagAgent), defaultAgent),
		KeySecret:      wordAfter(found[0], flagKeySecret),
		CommentTrigger: slices.Contains(found[0], flagCommentTrigger),
	}, true
}

func wordAfter(words []string, flag string) string {
	if at := slices.Index(words, flag); at >= 0 && at+1 < len(words) {
		return words[at+1]
	}
	return ""
}

// writtenSecrets are the names the file of spec reads where it runs the agent.
func writtenSecrets(spec WorkflowSpec) []string {
	body, ref := RenderWorkflowSpec(spec)
	if ref != nil {
		return nil
	}
	place, _ := agentPlace(spec.CI, linesOf(string(body)))
	return secretsIn(spec.CI, place)
}

var (
	secretWord     = regexp.MustCompile(`(?i)\bsecrets\b`)
	secretMention  = regexp.MustCompile(`(?i)\bsecrets\s*(?:\.\s*([a-z_][a-z0-9_-]*)|\[\s*['"]([^'"]+)['"]\s*\])`)
	variableInJob  = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)
	variableToMask = regexp.MustCompile(`# Set ([A-Za-z_][A-Za-z0-9_]*) as a masked project variable`)
)

// secretsIn lists every secret the lines name, in any spelling, sorted. On
// GitLab a secret is a variable like any other, so all of them count.
func secretsIn(ci string, lines []string) []string {
	text := strings.Join(lines, newlineStr)
	var names []string
	patterns := []*regexp.Regexp{secretMention}
	if ci == ciGitLab {
		patterns = []*regexp.Regexp{variableInJob, variableToMask}
	}
	for _, pattern := range patterns {
		for _, match := range pattern.FindAllStringSubmatch(text, -1) {
			names = append(names, strings.Join(match[1:], ""))
		}
	}
	if ci != ciGitLab && len(names) < len(secretWord.FindAllString(text, -1)) {
		names = append(names, unclearKey)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// agentPlace is where the file runs the agent: one step, or on GitLab the whole
// job, whose variables every line of its script can read.
func agentPlace(ci string, lines []string) ([]string, bool) {
	var found [][]string
	for start, line := range lines {
		if !opensPlace(ci, line) {
			continue
		}
		if item := lines[start:itemEnd(lines, start)]; slices.ContainsFunc(item, runsAgent) {
			found = append(found, item)
		}
	}
	if len(found) != 1 {
		return nil, false
	}
	return found[0], true
}

func opensPlace(ci, line string) bool {
	if ci == ciGitLab {
		return uncommented(line) != "" && indentOf(line) == 0
	}
	return strings.HasPrefix(strings.TrimSpace(line), "- ")
}

func runsAgent(line string) bool { return strings.Contains(uncommented(line), "verdict run ") }

func itemEnd(lines []string, start int) int {
	for i := start + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" && indentOf(lines[i]) <= indentOf(lines[start]) {
			return i
		}
	}
	return len(lines)
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

func valuesOf(lines []string, wanted string) []string {
	var values []string
	for _, line := range lines {
		if key, value, ok := yamlPair(line); ok && key == wanted && !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	return values
}

func yamlPair(line string) (key, value string, ok bool) {
	key, value, ok = strings.Cut(strings.TrimPrefix(uncommented(line), "- "), ":")
	value = strings.TrimSpace(value)
	if len(value) > 1 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}
	return strings.TrimSpace(key), value, ok
}

func uncommented(line string) string {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "#") {
		return ""
	}
	line, _, _ = strings.Cut(line, " #")
	return strings.TrimSpace(line)
}

const unclearKey = "<NAME>"

// keepHint says how to repeat the choices of the CI file that is already there,
// empty when this run makes the same ones.
func (st *state) keepHint() string {
	body := st.currentWorkflow()
	if body == "" {
		return ""
	}
	old := readOldChoices(st.ci.name, body)
	keep := st.keepSpec(&old).command()
	now := st.spec()
	switch {
	case old.agent == "" && st.req.Agent == "":
		return "init cannot read which agent " + st.ci.path() + " runs now, so name it yourself: " +
			keep + " --agent <name> --key-secret " + unclearKey + forceFlag
	case keep == now.command(), old.repeatedBy(now):
		return ""
	case strings.Contains(keep, unclearKey):
		return "to keep what " + st.ci.path() + " runs now: " + keep + forceFlag +
			", with the name of the secret its agent step reads (init cannot tell: " + old.unclear + ")"
	}
	return "to keep what " + st.ci.path() + " runs now: " + keep + forceFlag
}

// repeatedBy reports a run that writes the choices the file has already.
func (old *oldChoices) repeatedBy(now WorkflowSpec) bool {
	return old.agent == now.Agent && old.trigger == now.CommentTrigger && slices.Equal(old.secrets, writtenSecrets(now))
}

// keepSpec is this run with what it leaves open taken from the old file. An
// agent this run names brings its own key.
func (st *state) keepSpec(old *oldChoices) WorkflowSpec {
	keep := st.spec()
	keep.CommentTrigger = keep.CommentTrigger || old.trigger
	if old.agent == "" || firstNonEmpty(st.req.Agent, old.agent) != old.agent {
		return keep
	}
	keep.Agent = old.agent
	if keep.KeySecret == "" {
		keep.KeySecret = unclearKey
		if old.unclear == "" {
			keep.KeySecret = old.key
		}
	}
	return keep
}

// currentWorkflow is the CI file's text, empty when there is none to read. The
// write path looks at the file again and refuses what is not a regular file.
func (st *state) currentWorkflow() string {
	root, err := os.OpenRoot(st.req.RepoRootPath())
	if err != nil {
		return ""
	}
	defer root.Close()
	parent, err := readcommon.OpenDirectoryIn(root, st.ci.dirs[len(st.ci.dirs)-1])
	if err != nil {
		return ""
	}
	defer parent.Close()
	f, err := readcommon.OpenRegularNoSymlinkIn(parent, st.ci.base)
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	return string(raw)
}
