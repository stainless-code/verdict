package argvshape_test

import (
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/argvshape"
)

func TestRecordRedactsSecrets(t *testing.T) {
	t.Parallel()
	const prompt = "review the bundle"
	environ := []string{"ANTHROPIC_API_KEY=sk-ant-0123456789", "PATH=/usr/bin"}
	argv := []string{
		"claude", "-p", "--model", "opus", "--api-key", "plain-value",
		"--token=inline-value", "sk-ant-0123456789", prompt,
	}
	got, _ := argvshape.Record(argv, prompt, environ)
	want := []string{
		"claude", "-p", "--model", "opus", "--api-key", "***REDACTED***",
		"--token=***REDACTED***", "***REDACTED***", "<prompt>",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Record = %q, want %q", got, want)
	}
}

func TestRecordStackedSecretFlags(t *testing.T) {
	t.Parallel()
	argv := []string{"claude", "-p", "--token", "--api-key", "plain-value"}
	got, _ := argvshape.Record(argv, "", nil)
	want := []string{"claude", "-p", "--token", "--api-key", "***REDACTED***"}
	if !slices.Equal(got, want) {
		t.Fatalf("Record = %q, want %q", got, want)
	}
}

func TestRecordKeepsOrdinaryFlags(t *testing.T) {
	t.Parallel()
	const prompt = "review the bundle"
	argv := []string{"codex", "exec", "--model", "o3", "--max-turns", "12", prompt}
	got, _ := argvshape.Record(argv, prompt, nil)
	want := []string{"codex", "exec", "--model", "o3", "--max-turns", "12", "<prompt>"}
	if !slices.Equal(got, want) {
		t.Fatalf("Record = %q, want %q", got, want)
	}

	gotEmpty, _ := argvshape.Record([]string{"record", "acme/app", "local-1", "--note", ""}, "", nil)
	wantEmpty := []string{"record", "acme/app", "local-1", "--note", ""}
	if !slices.Equal(gotEmpty, wantEmpty) {
		t.Fatalf("Record(empty arg, empty prompt) = %q, want %q", gotEmpty, wantEmpty)
	}
}

func TestRecordReturnsTheSecretsItHid(t *testing.T) {
	t.Parallel()
	const prompt = "review the bundle"
	argv := []string{
		"claude", "--api-key", "plain-value", "--token=inline-value",
		"sk-ant-0123456789", prompt,
	}
	_, secrets := argvshape.Record(argv, prompt, []string{"ANTHROPIC_API_KEY=sk-ant-0123456789"})
	want := []string{"plain-value", "inline-value", "sk-ant-0123456789"}
	if !slices.Equal(secrets, want) {
		t.Fatalf("secrets = %q, want %q", secrets, want)
	}
}

func TestRecordNeverCollectsTheDirective(t *testing.T) {
	t.Parallel()
	const prompt = "review the bundle and write exactly one review file"
	shape, secrets := argvshape.Record([]string{"claude", "--token", prompt}, prompt, nil)
	if slices.Contains(secrets, prompt) {
		t.Fatalf("secrets = %q, want the directive excluded", secrets)
	}
	if shape[2] != "<prompt>" {
		t.Errorf("shape = %q, want the directive placeholder", shape)
	}
}

func TestRecordRedactsPositionalSecretAssignment(t *testing.T) {
	t.Parallel()
	argv := []string{"run", "acme/app", "API_TOKEN=s3cr3t-token-value", "FOO=bar"}
	shape, secrets := argvshape.Record(argv, "", nil)
	want := []string{"run", "acme/app", "API_TOKEN=***REDACTED***", "FOO=bar"}
	if !slices.Equal(shape, want) {
		t.Fatalf("Record = %q, want %q", shape, want)
	}
	if !slices.Equal(secrets, []string{"s3cr3t-token-value"}) {
		t.Fatalf("secrets = %q, want the positional assignment value", secrets)
	}
}

func TestRecordRedactsAssignmentInsideCommandString(t *testing.T) {
	t.Parallel()
	argv := []string{
		"verify", "acme/app", "5101", "--command",
		`API_KEY="two words" make test`,
		`--command`, `API_TOKEN='single quoted' go test ./...`,
	}
	shape, secrets := argvshape.Record(argv, "", nil)
	want := []string{
		"verify", "acme/app", "5101", "--command",
		`API_KEY="***REDACTED***" make test`,
		"--command", `API_TOKEN='***REDACTED***' go test ./...`,
	}
	if !slices.Equal(shape, want) {
		t.Fatalf("Record = %q, want %q", shape, want)
	}
	if !slices.Equal(secrets, []string{"two words", "single quoted"}) {
		t.Fatalf("secrets = %q, want both quoted command values", secrets)
	}
}
