package provenance

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	skillfs "github.com/stainless-code/verdict"
)

var fenceLine = regexp.MustCompile("^ {0,3}(`{3,})(.*)$")

var infoWord = regexp.MustCompile(`^[A-Za-z0-9_+.-]*$`)

func TestPromptsHashUnchanged(t *testing.T) {
	t.Chdir(t.TempDir())
	const want = "ab3effe8071c9005ba1cb9a26bdb450b962351ec11692607c2529540a88c3efb"
	if got := PromptsHash(); got != want {
		t.Fatalf("PromptsHash = %s, want %s from the embedded payload", got, want)
	}
}

func TestPromptBlocksBalanced(t *testing.T) {
	for _, name := range promptFiles {
		t.Run(name, func(t *testing.T) {
			for _, problem := range promptProblems(promptLines(t, name)) {
				t.Errorf("%s: %s", name, problem)
			}
		})
	}
}

func promptLines(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", skillfs.ProcedureDir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return strings.Split(string(raw), "\n")
}

func promptProblems(lines []string) []string {
	return append(fenceProblems(lines), detailsProblems(lines)...)
}

func fenceProblems(lines []string) []string {
	var problems []string
	var fences []int
	for i, line := range lines {
		fences, problems = stepFences(fences, problems, i+1, line)
	}
	return append(problems, unclosedFences(fences)...)
}

func stepFences(fences []int, problems []string, lineno int, line string) ([]int, []string) {
	m := fenceLine.FindStringSubmatch(strings.TrimRight(line, " \t"))
	if m == nil {
		return fences, problems
	}
	run, info := len(m[1]), strings.TrimSpace(m[2])
	if !infoWord.MatchString(info) {
		problems = append(problems, fmt.Sprintf("line %d: fence carries content on the fence line: %q", lineno, info))
	}
	if problem := nestingProblem(fences, run, info); problem != "" {
		problems = append(problems, fmt.Sprintf("line %d: %s", lineno, problem))
	}
	return closedFences(fences, run, info), problems
}

func nestingProblem(fences []int, run int, info string) string {
	if len(fences) == 0 {
		return ""
	}
	top := fences[len(fences)-1]
	if run < top || (run == top && info == "") {
		return ""
	}
	return fmt.Sprintf("%d-backtick fence inside a %d-backtick fence", run, top)
}

func closedFences(fences []int, run int, info string) []int {
	if len(fences) == 0 {
		return append(fences, run)
	}
	switch top := fences[len(fences)-1]; {
	case run == top && info == "":
		return fences[:len(fences)-1]
	case run < top:
		return append(fences, run)
	}
	return fences
}

func unclosedFences(fences []int) []string {
	if len(fences) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%d unclosed fence(s), innermost %d backticks", len(fences), fences[len(fences)-1])}
}

func detailsProblems(lines []string) []string {
	var problems []string
	depth := 0
	for i, line := range lines {
		depth, problems = stepDetails(depth, problems, i+1, line)
	}
	if depth == 0 {
		return problems
	}
	return append(problems, fmt.Sprintf("%d unclosed <details> block(s)", depth))
}

func stepDetails(depth int, problems []string, lineno int, line string) (int, []string) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "<details") {
		depth++
	}
	if !strings.HasPrefix(trimmed, "</details>") {
		return depth, problems
	}
	if depth--; depth < 0 {
		return 0, append(problems, fmt.Sprintf("line %d: </details> without an opener", lineno))
	}
	return depth, problems
}

func TestPromptProblems(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "balanced blocks",
			src:  "text\n```go\nfmt.Println()\n```\n<details>\nhidden\n</details>\n",
		},
		{
			name: "unclosed fence",
			src:  "```go\nfmt.Println()\n",
			want: []string{"unclosed fence"},
		},
		{
			name: "content on the fence line",
			src:  "```go fmt.Println()\n```\n",
			want: []string{"content on the fence line"},
		},
		{
			name: "four backticks closed by three",
			src:  "````markdown\n```\n````\n",
			want: []string{"unclosed fence"},
		},
		{
			name: "longer run nests inside a shorter one",
			src:  "```\n````\n```\n",
			want: []string{"inside a"},
		},
		{
			name: "orphan closer",
			src:  "</details>\n",
			want: []string{"without an opener"},
		},
		{
			name: "unclosed details",
			src:  "<details>\n",
			want: []string{"unclosed <details> block"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertProblems(t, promptProblems(strings.Split(tc.src, "\n")), tc.want)
		})
	}
}

func assertProblems(t *testing.T, got, want []string) {
	t.Helper()
	switch {
	case len(want) == 0 && len(got) != 0:
		t.Fatalf("promptProblems() = %v; want no problems", got)
	case len(want) != 0 && len(got) == 0:
		t.Fatalf("promptProblems() = no problems; want a problem containing %q", want[0])
	}
	for _, expected := range want {
		if !problemContains(got, expected) {
			t.Errorf("promptProblems() = %v; want a problem containing %q", got, expected)
		}
	}
}

func problemContains(problems []string, expected string) bool {
	for _, problem := range problems {
		if strings.Contains(problem, expected) {
			return true
		}
	}
	return false
}
