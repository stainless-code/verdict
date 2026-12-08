package serve

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/lsp"
)

const lspRationale = "The quoted code does not behave as the finding describes."

// lspCommand runs one executeCommand through a whole stdio session over root
// and returns the command's response frame.
func lspCommand(t *testing.T, root, command string, argument map[string]any) string {
	t.Helper()
	call, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "workspace/executeCommand",
		"params": map[string]any{"command": command, "arguments": []any{argument}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var in, out bytes.Buffer
	for _, frame := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`,
		string(call),
		`{"jsonrpc":"2.0","id":3,"method":"shutdown"}`,
		`{"jsonrpc":"2.0","method":"exit"}`,
	} {
		fmt.Fprintf(&in, "Content-Length: %d\r\n\r\n%s", len(frame), frame)
	}
	server := lsp.New(&lsp.Config{Roots: []string{root}, NoWatch: true, Now: fixedNow})
	if err := server.Serve(t.Context(), &in, &out); err != nil {
		t.Fatalf("lsp Serve: %v\n%s", err, out.String())
	}
	for _, part := range strings.Split(out.String(), "Content-Length: ")[1:] {
		if _, body, ok := strings.Cut(part, "\r\n\r\n"); ok && strings.Contains(body, `"id":2,`) {
			return body
		}
	}
	t.Fatalf("no response to the command in %q", out.String())
	return ""
}

// TestLSPTriageReadsTheSameInReportAndServe triages one finding through the
// language server and its twin through POST /v1/triage, then reads both: the
// store bytes, `report --json`, `show --json`, and the served finding are the
// same.
func TestLSPTriageReadsTheSameInReportAndServe(t *testing.T) {
	t.Parallel()
	viaLSP, viaServe := writeFixture(t, fixtureFiles()), writeFixture(t, fixtureFiles())

	reply := lspCommand(t, viaLSP, lsp.CommandDismiss, map[string]any{
		"root": query.RootID(mustAbs(t, viaLSP)), "bundle": "1234", "sig": sigCrit, "rationale": lspRationale,
	})
	if !strings.Contains(reply, `"verb":"lsp"`) ||
		!strings.Contains(reply, `"data":{"sig":"`+sigCrit+`","status":"false-positive"}`) {
		t.Fatalf("dismiss answered %s", reply)
	}

	ts, server := interactiveServer(t, testLayer(viaServe, nil))
	body := `{"root":"` + query.RootID(mustAbs(t, viaServe)) + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + lspRationale + `"}`
	if got := post(t, ts, "/v1/triage", body, writeHeaders(server)); got.status != http.StatusOK {
		t.Fatalf("serve triage = %d %s", got.status, got.body)
	}

	if lspStore, serveStore := storeBytes(t, viaLSP), storeBytes(t, viaServe); lspStore != serveStore {
		t.Errorf("findings.json differs\nlsp:\n%s\nserve:\n%s", lspStore, serveStore)
	}

	show := []string{"show", "acme/app", "1234", "--sig", sigCrit, "--json"}
	shown := cliEnvelope(t, viaLSP, show...)["data"]
	item := asMap(t, asMap(t, shown)["item"])
	if item["status"] != "false-positive" || item["rationale"] != lspRationale {
		t.Fatalf("show after an lsp dismiss = status %v rationale %v", item["status"], item["rationale"])
	}
	sameJSON(t, "show data after an lsp dismiss", cliEnvelope(t, viaServe, show...)["data"], shown)

	report := []string{"report", "acme/app", "1234", "--json"}
	sameJSON(t, "report data after an lsp dismiss",
		cliEnvelope(t, viaServe, report...)["data"], cliEnvelope(t, viaLSP, report...)["data"])

	sameJSON(t, "served finding after an lsp dismiss", shown, servedFinding(t, viaLSP, sigCrit))
}

// storeBytes is bundle 1234's findings store.
func storeBytes(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".verdict", "state", "1234", "findings.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// servedFinding is the data `serve` answers for one finding of bundle 1234.
func servedFinding(t *testing.T, root, sig string) any {
	t.Helper()
	read := testServer(t, testLayer(root, nil))
	got := call(t, read, http.MethodGet, "/v1/roots/"+query.RootID(mustAbs(t, root))+
		"/bundles/1234/findings/"+sig, "", bearer())
	if got.status != http.StatusOK {
		t.Fatalf("served finding = %d %s", got.status, got.body)
	}
	var envelope map[string]any
	if err := json.Unmarshal(got.body, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope["data"]
}
