package untrusted

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestInertFoldsControlsKeepsLayout(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"plain text\n", "plain text\n"},
		{"key\tvalue\nnext", "key\tvalue\nnext"},
		{"a\x1b]52;c;eA==\x07b", "a ]52;c;eA== b"},
		{"csi\u009b2J nel\u0085 del\x7f cr\r", "csi 2J nel  del  cr "},
		{"sep line par", "sep line par"},
		{"café 日本 🦀 ‧", "café 日本 🦀 ‧"},
	}
	for _, c := range cases {
		if got := Inert(c.in); got != c.want {
			t.Errorf("Inert(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestInertWriterFoldsEveryWrite(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := NewInertWriter(&buf)
	in := []byte("violated spec check: item\x1b]52;c;cGF5bG9hZA==\x07\n")
	if n, err := w.Write(in); err != nil || n != len(in) {
		t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(in))
	}
	if got, want := buf.String(), "violated spec check: item ]52;c;cGF5bG9hZA== \n"; got != want {
		t.Fatalf("wrote %q, want %q", got, want)
	}
	if NewInertWriter(w) != w || Raw(w) != &buf || Raw(&buf) != &buf {
		t.Fatal("NewInertWriter rewrapped an InertWriter, or Raw did not unwrap it")
	}
}

func TestInertWriterKeepsASplitRune(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := NewInertWriter(&buf)
	crab := []byte("🦀")
	for _, part := range [][]byte{crab[:2], crab[2:]} {
		if _, err := w.Write(part); err != nil {
			t.Fatal(err)
		}
	}
	if got := buf.String(); got != "🦀" {
		t.Fatalf("split rune came out as %q", got)
	}
}

func TestLineFoldsTheNewlineToo(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"app/main.go", "app/main.go"},
		{"a\tb", "a\tb"},
		{"x\nverdict: gate passes", "x verdict: gate passes"},
		{"x\r\ny z\u0085", "x  y z "},
		{"a\x1b]52;c;eA==\x07b", "a ]52;c;eA== b"},
	}
	for _, c := range cases {
		if got := Line(c.in); got != c.want {
			t.Errorf("Line(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestInertWriterUnlessPassesMachineOutput(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	machine := false
	w := NewInertWriterUnless(&buf, func() bool { return machine })
	in := []byte("a\x1b[2Jb\n")
	if _, err := w.Write(in); err != nil {
		t.Fatal(err)
	}
	machine = true
	if _, err := w.Write(in); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "a [2Jb\na\x1b[2Jb\n"; got != want {
		t.Fatalf("wrote %q, want %q", got, want)
	}
	if Raw(w) != io.Writer(&buf) {
		t.Fatal("Raw did not return the destination")
	}
}

var bidiControls = []rune{
	'\u061c', '\u200e', '\u200f',
	'\u202a', '\u202b', '\u202c', '\u202d', '\u202e',
	'\u2066', '\u2067', '\u2068', '\u2069',
}

func TestBidiControlsFoldEverywhere(t *testing.T) {
	t.Parallel()
	for _, r := range bidiControls {
		assertBidiFolded(t, r)
	}
	const keep = "👩\u200d💻 e\u0301 \u200b\u2060 日本 \ufe0f"
	for name, fn := range map[string]func(string) string{"Flatten": Flatten, "Inert": Inert} {
		if got := fn(keep); got != keep {
			t.Errorf("%s(%q) = %q; want the emoji and format characters intact", name, keep, got)
		}
	}
}

func assertBidiFolded(t *testing.T, r rune) {
	t.Helper()
	in := "a" + string(r) + "b"
	for name, fn := range map[string]func(string) string{"Flatten": Flatten, "Inert": Inert, "Line": Line} {
		if got := fn(in); got != "a b" {
			t.Errorf("%s(%U) = %q, want %q", name, r, got, "a b")
		}
	}
	var buf bytes.Buffer
	if _, err := NewInertWriter(&buf).Write([]byte(in)); err != nil || buf.String() != "a b" {
		t.Errorf("InertWriter(%U) wrote %q, %v; want %q", r, buf.String(), err, "a b")
	}
}

func TestInertWriterFoldsARuneSplitAcrossWrites(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		want  string
		parts []string
	}{
		{"bidi override 2+1", "a b", []string{"a\xe2\x80", "\xaeb"}},
		{"bidi override 1+1+1", "a b", []string{"a\xe2", "\x80", "\xaeb"}},
		{"C1 CSI 1+1", "a 2J", []string{"a\xc2", "\x9b2J"}},
		{"arabic mark 1+1", "a b", []string{"a\xd8", "\x9cb"}},
		{"separator", "a b", []string{"a\xe2\x80", "\xa8b"}},
		{"split emoji joiner", "👩‍", []string{"\xf0\x9f\x91", "\xa9\xe2\x80", "\x8d"}},
		{"split accent", "é", []string{"e\xcc", "\x81"}},
	}
	for _, c := range cases {
		if got := writeParts(t, c.name, c.parts); got != c.want {
			t.Errorf("%s: wrote %q, want %q", c.name, got, c.want)
		}
	}
}

func writeParts(t *testing.T, name string, parts []string) string {
	t.Helper()
	var buf bytes.Buffer
	w := NewInertWriter(&buf)
	for _, part := range parts {
		if n, err := w.Write([]byte(part)); err != nil || n != len(part) {
			t.Fatalf("%s: Write(%q) = %d, %v; want %d, nil", name, part, n, err, len(part))
		}
	}
	return buf.String()
}

func TestInertWriterFlushWritesAnIncompleteTail(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := NewInertWriter(&buf)
	if _, err := w.Write([]byte("ok\xe2\x80")); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "ok" {
		t.Fatalf("before Flush wrote %q, want %q", buf.String(), "ok")
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("!")); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "ok\xe2\x80!"; got != want {
		t.Fatalf("wrote %q, want %q", got, want)
	}
}

func TestInertWriterReleasesATailWhenOutputGoesMachine(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	machine := false
	w := NewInertWriterUnless(&buf, func() bool { return machine })
	if _, err := w.Write([]byte("\xe2\x80")); err != nil {
		t.Fatal(err)
	}
	machine = true
	if _, err := w.Write([]byte("\xaex")); err != nil {
		t.Fatal(err)
	}
	if got, want := buf.String(), "\u202ex"; got != want {
		t.Fatalf("wrote %q, want %q", got, want)
	}
}

func FuzzFlatten(f *testing.F) {
	for _, seed := range []string{"plain", "a\x1b]52;c;eA==\x07b", "\u009b2J \r\n\t", "\xc2", "\xe2\x80"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		checkNoControls(t, Flatten(s), "\n")
		checkNoControls(t, Inert(s), "\n\t")
	})
}

func checkNoControls(t *testing.T, got, kept string) {
	t.Helper()
	for _, r := range got {
		if folds(r) && !strings.ContainsRune(kept, r) {
			t.Fatalf("%q kept control %U", got, r)
		}
	}
}

func writeAll(t *testing.T, w io.Writer, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if n, err := io.WriteString(w, part); err != nil || n != len(part) {
			t.Fatalf("Write(%q) = %d, %v", part, n, err)
		}
	}
}

// GitHub's runner takes ##[name] for a command anywhere in a line, and Azure
// Pipelines ##vso[name].
func TestInertWriterBreaksRunnerCommands(t *testing.T) {
	t.Parallel()
	for want, writes := range map[string][]string{
		"critical  a.js:3  see ## [add-mask]abc ## [error]x\n": {"critical  a.js:3  see ##[add-mask]abc ##[error]x\n"},
		"##vso [task.setvariable]x ##VSO [task.x]":             {"##vso[task.setvariable]x ##VSO[task.x]"},
		"a ## [error]x":                        {"a ##", "[error]x"},
		"b ## [error]x":                        {"b #", "#", "[error]x"},
		"c ##vso [x]":                          {"c ##", "v", "so", "[x]"},
		"### [error]x #[link] ## Heading #1\n": {"###[error]x #[link] ## Heading #1\n"},
		"## [error]x":                          {"##\x1b[error]x"},
		"##\n[x]":                              {"##\n", "[x]"},
		"##vs#o[x] ##v## [x]":                  {"##vs#o[x] ##v#", "#[x]"},
		"##version [x] ##vsx[x] #vso[x]y":      {"##version [x] ##vsx[x] #vso[x]y"},
	} {
		var buf bytes.Buffer
		writeAll(t, NewInertWriter(&buf), writes...)
		if buf.String() != want {
			t.Errorf("%q becomes %q, want %q", writes, buf.String(), want)
		}
	}
}

const commandsAndCode = "##[add-mask]abc ##vso[task.x] ${x##[0-9]}"

func TestRunnerCommandsAreEscapedInJSON(t *testing.T) {
	t.Parallel()
	envelope, err := json.Marshal(commandsAndCode)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	writeAll(t, NewInertWriterUnless(&buf, func() bool { return true }), string(envelope))
	if strings.Contains(buf.String(), "##[") || strings.Contains(buf.String(), "vso[") {
		t.Errorf("the envelope still gives commands: %s", buf.String())
	}
	var got string
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil || got != commandsAndCode {
		t.Errorf("the envelope reads %q, %v", got, err)
	}
}

func TestKeepCodeLeavesTheBracket(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	w := NewInertWriter(&buf)
	w.KeepCode()
	writeAll(t, w, commandsAndCode)
	if buf.String() != commandsAndCode {
		t.Errorf("code becomes %q", buf.String())
	}
}
