package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	learncore "github.com/stainless-code/verdict/internal/core/learn"
	"github.com/stainless-code/verdict/internal/core/query"
	triagecore "github.com/stainless-code/verdict/internal/core/triage"
)

const interactiveRationale = "This finding is a false alarm, verified against the diff."

func interactiveServer(t *testing.T, layer Layer) (*httptest.Server, *Server) {
	t.Helper()
	server, err := New(&Config{Port: testPort, Token: testToken, Now: fixedNow, Layer: layer})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(server.Handler())
	ts.Client().CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	t.Cleanup(ts.Close)
	return ts, server
}

func post(
	t *testing.T, ts *httptest.Server, path, body string, headers map[string]string,
) result {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = testHost
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return result{status: resp.StatusCode, header: resp.Header, body: raw}
}

func writeHeaders(server *Server) map[string]string {
	hdrs := bearer()
	hdrs["Content-Type"] = "application/json"
	hdrs["Origin"] = "http://127.0.0.1:47123"
	hdrs["X-Verdict-CSRF"] = server.csrf
	return hdrs
}

func TestPostsRefusedWithoutInteractive(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts := testServer(t, testLayer(root, nil))
	before := snapshotState(t, root)
	for _, path := range []string{"/v1/triage", "/v1/kb/promote"} {
		got := post(t, ts, path, `{}`, bearer())
		if got.status != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want 405 (%s)", path, got.status, got.body)
		}
		if !strings.Contains(got.header.Get("Allow"), http.MethodGet) {
			t.Errorf("POST %s Allow = %q, want GET", path, got.header.Get("Allow"))
		}
	}
	if after := snapshotState(t, root); !maps.Equal(before, after) {
		t.Fatalf("a refused POST changed the fixture tree:\nbefore: %v\nafter:  %v", before, after)
	}
}

func TestHealthAdvertisesInteractive(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	layer := testLayer(root, nil)
	ts, server := interactiveServer(t, layer)
	if server.csrf == "" {
		t.Fatal("an interactive server must mint a CSRF token")
	}
	got := call(t, ts, http.MethodGet, "/v1/health", "", bearer())
	if got.status != http.StatusOK {
		t.Fatalf("health = %d, want 200 (%s)", got.status, got.body)
	}
	if !strings.Contains(string(got.body), `"interactive": true`) {
		t.Errorf("health = %s, want interactive true", got.body)
	}
	if !strings.Contains(string(got.body), `"csrf": "`+server.csrf+`"`) {
		t.Errorf("health = %s, want the session csrf", got.body)
	}
	if server.csrf == testToken {
		t.Error("the CSRF token must not be the session token")
	}
	plain := testServer(t, layer)
	plainBody := call(t, plain, http.MethodGet, "/v1/health", "", bearer()).body
	if strings.Contains(string(plainBody), "csrf") || strings.Contains(string(plainBody), "interactive") {
		t.Errorf("plain health = %s, must not advertise interactive or csrf", plainBody)
	}
}

type refusalCase struct { //nolint:govet // table row; field order reads as the case
	name    string
	path    string
	body    string
	headers map[string]string
	status  int
	reason  string
}

func runRefusalCases(t *testing.T, ts *httptest.Server, root string, cases []refusalCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertRefusalCase(t, ts, root, &tc)
		})
	}
}

func assertRefusalCase(t *testing.T, ts *httptest.Server, root string, tc *refusalCase) {
	t.Helper()
	before := snapshotState(t, root)
	got := post(t, ts, tc.path, tc.body, tc.headers)
	if got.status != tc.status {
		t.Fatalf("status = %d, want %d (%s)", got.status, tc.status, got.body)
	}
	if !strings.Contains(string(got.body), `"reason":"`+tc.reason+`"`) {
		t.Errorf("body = %s, want reason %s", got.body, tc.reason)
	}
	if after := snapshotState(t, root); !maps.Equal(before, after) {
		t.Fatalf("a refused write changed the tree")
	}
}

func TestInteractiveCSRFRefusals(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	headers := func(token string) map[string]string {
		hdrs := writeHeaders(server)
		if token == "" {
			delete(hdrs, "X-Verdict-CSRF")
		} else {
			hdrs["X-Verdict-CSRF"] = token
		}
		return hdrs
	}
	runRefusalCases(t, ts, root, []refusalCase{
		{name: "absent", path: "/v1/triage", body: payload, headers: headers(""), status: http.StatusForbidden, reason: "bad-csrf"},
		{name: "short", path: "/v1/triage", body: payload, headers: headers("z"), status: http.StatusForbidden, reason: "bad-csrf"},
		{name: "same length wrong", path: "/v1/triage", body: payload, headers: headers(strings.Repeat("z", len(server.csrf))), status: http.StatusForbidden, reason: "bad-csrf"},
	})
}

func TestInteractiveOriginRefusals(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	headers := func(origin string) map[string]string {
		hdrs := writeHeaders(server)
		if origin == "" {
			delete(hdrs, "Origin")
		} else {
			hdrs["Origin"] = origin
		}
		return hdrs
	}
	runRefusalCases(t, ts, root, []refusalCase{
		{name: "absent", path: "/v1/triage", body: payload, headers: headers(""), status: http.StatusForbidden, reason: "bad-origin"},
		{name: "foreign", path: "/v1/triage", body: payload, headers: headers("https://evil.test"), status: http.StatusForbidden, reason: "bad-origin"},
		{name: "opaque null", path: "/v1/triage", body: payload, headers: headers("null"), status: http.StatusForbidden, reason: "bad-origin"},
		{name: "wrong port", path: "/v1/triage", body: payload, headers: headers("http://127.0.0.1:9999"), status: http.StatusForbidden, reason: "bad-origin"},
		{name: "wrong scheme", path: "/v1/triage", body: payload, headers: headers("https://127.0.0.1:47123"), status: http.StatusForbidden, reason: "bad-origin"},
	})
}

func TestInteractiveContentTypeRefusal(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	hdrs := writeHeaders(server)
	hdrs["Content-Type"] = "text/plain"
	runRefusalCases(t, ts, root, []refusalCase{
		{name: "text plain", path: "/v1/kb/promote", body: `{"root":"x"}`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-content-type"},
	})
}

func TestInteractiveBadBodyRefusals(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	hdrs := writeHeaders(server)
	runRefusalCases(t, ts, root, []refusalCase{
		{name: "unknown field", path: "/v1/kb/promote", body: `{"root":"` + rootID + `","surprise":1}`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-body"},
		{name: "trailing value", path: "/v1/kb/promote", body: `{"root":"` + rootID + `"} {}`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-body"},
		{name: "oversized", path: "/v1/kb/promote", body: `{"root":"` + strings.Repeat("x", 70*1024) + `"}`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-body"},
		{name: "null body", path: "/v1/kb/promote", body: `null`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-body"},
		{name: "array body", path: "/v1/triage", body: `[]`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-body"},
		{name: "string body", path: "/v1/triage", body: `"root"`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-body"},
		{name: "number body", path: "/v1/triage", body: `42`, headers: hdrs, status: http.StatusBadRequest, reason: "bad-body"},
	})
}

const kbSeedRow = `{"id":"kb-rule-1","rule":"Always quote shell arguments","scope":"src/*.go",` +
	`"provenance":"manual","rigor":"pointed","hits":0,"false_hits":0,"judged":0,"status":"active"}`

func kbCitedFinding(sig string) string {
	return strings.TrimSuffix(finding(sig, "open", "critical", "walked"), "}") + `,"kb":["kb-rule-1"]}`
}

func triageParityFiles() map[string]string {
	files := fixtureFiles()
	files[".verdict/state/1234/findings.json"] = "[" + strings.Join([]string{
		kbCitedFinding(sigCrit),
		finding(sigImp, "open", "important", "pointed"),
		finding(sigAddr, "addressed", "important", "walked"),
	}, ",") + "]"
	files[".verdict/kb.jsonl"] = kbSeedRow + "\n"
	return files
}

func TestInteractiveTriageSuccessParity(t *testing.T) {
	t.Parallel()
	files := triageParityFiles()
	httpDir := writeFixture(t, files)
	serviceDir := writeFixture(t, files)
	ts, server := interactiveServer(t, testLayer(httpDir, nil))
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	got := post(t, ts, "/v1/triage", payload, writeHeaders(server))
	if got.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", got.status, got.body)
	}
	env := decode(t, got.body)
	if env["error"] != nil {
		t.Fatalf("error = %v, want null (%s)", env["error"], got.body)
	}
	data := asMap(t, env["data"])
	if asString(t, data["sig"]) != sigCrit || asString(t, data["status"]) != "false-positive" {
		t.Errorf("data = %v, want the flipped sig and status", data)
	}
	_, serviceRef := triagecore.Run(t.Context(), &triagecore.Request{
		Runtime: &core.Runtime{Now: fixedNow}, Pr: "1234", RepoRoot: serviceDir,
		Sig: sigCrit, Status: "false-positive", Rationale: interactiveRationale,
	})
	if serviceRef != nil {
		t.Fatalf("service triage refused: %v", serviceRef)
	}
	assertFileParity(t, filepath.Join(httpDir, ".verdict/state/1234/findings.json"),
		filepath.Join(serviceDir, ".verdict/state/1234/findings.json"))
	assertFileParity(t, filepath.Join(httpDir, ".verdict/kb.jsonl"),
		filepath.Join(serviceDir, ".verdict/kb.jsonl"))
	raw, err := os.ReadFile(filepath.Join(httpDir, ".verdict/state/1234/findings.json"))
	if err != nil {
		t.Fatalf("findings: %v", err)
	}
	if !strings.Contains(string(raw), `"false-positive"`) {
		t.Errorf("findings = %s, want the false-positive flip", raw)
	}
	assertKBChargedParity(t, httpDir, serviceDir)
}

func assertKBChargedParity(t *testing.T, httpDir, serviceDir string) {
	t.Helper()
	kbBytes, err := os.ReadFile(filepath.Join(httpDir, ".verdict/kb.jsonl"))
	if err != nil {
		t.Fatalf("kb.jsonl: %v", err)
	}
	if len(kbBytes) == 0 {
		t.Error("kb.jsonl is empty: the parity leg compared two absent stores")
	}
	if !strings.Contains(string(kbBytes), `"id":"kb-rule-1"`) {
		t.Errorf("kb.jsonl = %s, want the cited rule's row", kbBytes)
	}
	if string(kbBytes) == kbSeedRow+"\n" {
		t.Errorf("kb.jsonl = %s, want a credited counter after the flip", kbBytes)
	}
	joins, err := os.ReadFile(filepath.Join(httpDir, ".verdict/kb-joins.jsonl"))
	if err != nil {
		t.Fatalf("kb-joins.jsonl: %v", err)
	}
	if !strings.Contains(string(joins), `"outcome":"false-positive"`) {
		t.Errorf("kb-joins.jsonl = %s, want the false-positive credit row", joins)
	}
	assertFileParity(t, filepath.Join(httpDir, ".verdict/kb-joins.jsonl"),
		filepath.Join(serviceDir, ".verdict/kb-joins.jsonl"))
}

func TestInteractiveKBPromoteParity(t *testing.T) {
	t.Parallel()
	httpDir := writeFixture(t, fixtureFiles())
	serviceDir := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(httpDir, nil))
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","rule":"Never log secrets in error paths",` +
		`"scope":"src/*.go","rigor":"pointed"}`
	got := post(t, ts, "/v1/kb/promote", payload, writeHeaders(server))
	if got.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", got.status, got.body)
	}
	env := decode(t, got.body)
	if env["error"] != nil {
		t.Fatalf("error = %v, want null (%s)", env["error"], got.body)
	}
	if _, ref := learncore.Run(t.Context(), &learncore.Request{
		Runtime: &core.Runtime{Now: fixedNow}, RepoRoot: serviceDir,
		Rule: "Never log secrets in error paths", Scope: "src/*.go", Rigor: "pointed",
	}); ref != nil {
		t.Fatalf("service learn refused: %v", ref)
	}
	assertFileParity(t, filepath.Join(httpDir, ".verdict/kb.jsonl"),
		filepath.Join(serviceDir, ".verdict/kb.jsonl"))
	kbBytes, err := os.ReadFile(filepath.Join(httpDir, ".verdict/kb.jsonl"))
	if err != nil {
		t.Fatalf("kb.jsonl: %v", err)
	}
	if !strings.Contains(string(kbBytes), `"rule":"Never log secrets in error paths"`) {
		t.Errorf("kb.jsonl = %s, want the appended rule", kbBytes)
	}
}

func TestInteractiveTriageRefusalEnvelope(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"too short"}`
	before := snapshotState(t, root)
	got := post(t, ts, "/v1/triage", payload, writeHeaders(server))
	if got.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", got.status, got.body)
	}
	if !strings.Contains(string(got.body), `"code": "rationale-required"`) {
		t.Errorf("body = %s, want rationale-required", got.body)
	}
	if after := snapshotState(t, root); !maps.Equal(before, after) {
		t.Fatalf("a refused triage changed the tree")
	}
}

func TestInteractiveRootBundleConfinement(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	hdrs := writeHeaders(server)
	runRefusalCases(t, ts, root, []refusalCase{
		{name: "unknown root", path: "/v1/triage", body: `{"root":"000000000000","bundle":"1234","sig":"` + sigCrit + `","status":"false-positive","rationale":"` + interactiveRationale + `"}`, headers: hdrs, status: http.StatusNotFound, reason: "not-found"},
		{name: "unknown root for kb", path: "/v1/kb/promote", body: `{"root":"000000000000","rule":"r","scope":"s"}`, headers: hdrs, status: http.StatusNotFound, reason: "not-found"},
	})
	t.Run("traversal bundle", func(t *testing.T) {
		before := snapshotState(t, root)
		payload := `{"root":"` + rootID + `","bundle":"../x","sig":"` + sigCrit +
			`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
		got := post(t, ts, "/v1/triage", payload, hdrs)
		if got.status != http.StatusOK {
			t.Fatalf("status = %d, want 200 refusal (%s)", got.status, got.body)
		}
		if !strings.Contains(string(got.body), `"code": "bad-flags"`) {
			t.Errorf("body = %s, want the bundle-name refusal", got.body)
		}
		if after := snapshotState(t, root); !maps.Equal(before, after) {
			t.Fatalf("a traversal refusal changed the tree")
		}
	})
}

func TestInteractiveStaticExportCarriesNoToken(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	layer := testLayer(root, nil)
	_, server := interactiveServer(t, layer)
	dest := filepath.Join(exportTempDir(t), "export")
	if err := exportHTML(t.Context(), dest, layer, fixedNow()); err != nil {
		t.Fatalf("exportHTML: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dest, "data.json"))
	if err != nil {
		t.Fatalf("data.json: %v", err)
	}
	if strings.Contains(string(raw), server.csrf) {
		t.Errorf("data.json carries the CSRF value")
	}
	if strings.Contains(string(raw), `"csrf"`) {
		t.Errorf("data.json carries a csrf field: %s", raw)
	}
}

var writeMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPut, http.MethodOptions,
}

func assertMethod405(t *testing.T, ts *httptest.Server, method, path string) {
	t.Helper()
	got := call(t, ts, method, path, "", bearer())
	if got.status != http.StatusMethodNotAllowed {
		t.Errorf("%s %s = %d, want 405 (%s)", method, path, got.status, got.body)
		return
	}
	if allow := got.header.Get("Allow"); !strings.Contains(allow, http.MethodPost) {
		t.Errorf("%s %s Allow = %q, want POST", method, path, allow)
	}
	if strings.Contains(string(got.body), "read-only") {
		t.Errorf("%s %s body answers read-only: %s", method, path, got.body)
	}
}

func TestInteractiveMethodNotAllowed(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, _ := interactiveServer(t, testLayer(root, nil))
	for _, path := range []string{"/v1/triage", "/v1/kb/promote"} {
		for _, method := range writeMethods {
			assertMethod405(t, ts, method, path)
		}
	}
}

func TestHealthReadOnlyPosture(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	layer := testLayer(root, nil)
	interactive, _ := interactiveServer(t, layer)
	got := call(t, interactive, http.MethodGet, "/v1/health", "", bearer())
	if got.status != http.StatusOK {
		t.Fatalf("interactive health = %d, want 200 (%s)", got.status, got.body)
	}
	if !strings.Contains(string(got.body), `"read_only": false`) {
		t.Errorf("interactive health = %s, want read_only false", got.body)
	}
	plain := testServer(t, layer)
	plainBody := call(t, plain, http.MethodGet, "/v1/health", "", bearer()).body
	if !strings.Contains(string(plainBody), `"read_only": true`) {
		t.Errorf("default health = %s, want read_only true", plainBody)
	}
}

func TestInteractiveCharsetContentTypeAccepted(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	hdrs := writeHeaders(server)
	hdrs["Content-Type"] = "application/json; charset=utf-8"
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	got := post(t, ts, "/v1/triage", payload, hdrs)
	if got.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", got.status, got.body)
	}
	if env := decode(t, got.body); env["error"] != nil {
		t.Fatalf("error = %v, want null (%s)", env["error"], got.body)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".verdict/state/1234/findings.json"))
	if err != nil {
		t.Fatalf("findings: %v", err)
	}
	if !strings.Contains(string(raw), `"false-positive"`) {
		t.Errorf("findings = %s, want the false-positive flip", raw)
	}
}

type invalidateCountingLayer struct {
	Layer
	count *int
}

func (l invalidateCountingLayer) Invalidate() {
	*l.count++
	l.Layer.Invalidate()
}

func (l invalidateCountingLayer) Changes(ctx context.Context) <-chan query.Change {
	if source, ok := l.Layer.(changeSource); ok {
		return source.Changes(ctx)
	}
	return nil
}

func TestInteractiveTriageInvalidatesCache(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	count := 0
	layer := invalidateCountingLayer{Layer: testLayer(root, nil), count: &count}
	ts, server := interactiveServer(t, layer)
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	got := post(t, ts, "/v1/triage", payload, writeHeaders(server))
	if got.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", got.status, got.body)
	}
	if env := decode(t, got.body); env["error"] != nil {
		t.Fatalf("error = %v, want null (%s)", env["error"], got.body)
	}
	if count != 1 {
		t.Errorf("Invalidate calls = %d, want 1 after one triage", count)
	}
}

type errorLayer struct {
	Layer
}

func (l errorLayer) Changes(ctx context.Context) <-chan query.Change {
	if source, ok := l.Layer.(changeSource); ok {
		return source.Changes(ctx)
	}
	return nil
}

func (errorLayer) ResolveBundle(string, string) (string, string, error) {
	return "", "", errors.New("boom")
}

func TestInteractiveResolveFailureFailsClosed(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	layer := errorLayer{Layer: testLayer(root, nil)}
	ts, server := interactiveServer(t, layer)
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	before := snapshotState(t, root)
	got := post(t, ts, "/v1/triage", payload, writeHeaders(server))
	if got.status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (%s)", got.status, got.body)
	}
	if !strings.Contains(string(got.body), `"reason":"internal"`) {
		t.Errorf("body = %s, want reason internal", got.body)
	}
	if after := snapshotState(t, root); !maps.Equal(before, after) {
		t.Fatalf("a failed resolution changed the tree")
	}
}

func triagePayload(rootID, sig string) string {
	return `{"root":"` + rootID + `","bundle":"1234","sig":"` + sig +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
}

func TestInteractiveTriageBadSig(t *testing.T) {
	t.Parallel()
	files := fixtureFiles()
	files[".verdict/state/1234/findings.json"] = "[" + finding(sigCrit, "open", "critical", "walked") + "]"
	root := writeFixture(t, files)
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	hdrs := writeHeaders(server)
	runRefusalCases(t, ts, root, []refusalCase{
		{name: "empty", path: "/v1/triage", body: triagePayload(rootID, ""), headers: hdrs, status: http.StatusBadRequest, reason: "bad-sig"},
		{name: "uppercase", path: "/v1/triage", body: triagePayload(rootID, "C111111111111111111111111111111111111111"), headers: hdrs, status: http.StatusBadRequest, reason: "bad-sig"},
		{name: "too short", path: "/v1/triage", body: triagePayload(rootID, "abc"), headers: hdrs, status: http.StatusBadRequest, reason: "bad-sig"},
		{name: "not hex", path: "/v1/triage", body: triagePayload(rootID, "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"), headers: hdrs, status: http.StatusBadRequest, reason: "bad-sig"},
	})
}

func withheldTriageFinding(sig string) string {
	receipt := `,"withheld":{"source":"agent","reason":"operator suppressed",` +
		`"at":"2026-01-01T00:00:00Z"}`
	return strings.TrimSuffix(finding(sig, "open", "critical", "walked"), "}") + receipt + "}"
}

func TestInteractiveTriageWithheldRefused(t *testing.T) {
	t.Parallel()
	files := fixtureFiles()
	files[".verdict/state/1234/findings.json"] = "[" + withheldTriageFinding(sigCrit) + "]"
	root := writeFixture(t, files)
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	before := snapshotState(t, root)
	got := post(t, ts, "/v1/triage", payload, writeHeaders(server))
	if got.status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (%s)", got.status, got.body)
	}
	if !strings.Contains(string(got.body), `"reason":"not-found"`) {
		t.Errorf("body = %s, want reason not-found", got.body)
	}
	if after := snapshotState(t, root); !maps.Equal(before, after) {
		t.Fatalf("a withheld refusal changed the tree")
	}
	raw, err := os.ReadFile(filepath.Join(root, ".verdict/state/1234/findings.json"))
	if err != nil {
		t.Fatalf("findings: %v", err)
	}
	if !strings.Contains(string(raw), `"status":"open"`) || strings.Contains(string(raw), "false-positive") {
		t.Errorf("findings = %s, want the withheld finding still open", raw)
	}
	if _, err := os.Stat(filepath.Join(root, ".verdict/kb.jsonl")); !os.IsNotExist(err) {
		t.Errorf("kb.jsonl = %v, want no store written", err)
	}
}

func postConcurrent(ts *httptest.Server, path, body string, headers map[string]string) (int, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, ts.URL+path, strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Host = testHost
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return 0, err
	}
	return resp.StatusCode, nil
}

func statusesBySig(entries []map[string]any) map[string]string {
	got := map[string]string{}
	for _, entry := range entries {
		sig, ok := entry["sig"].(string)
		if !ok {
			continue
		}
		status, ok := entry["status"].(string)
		if !ok {
			continue
		}
		got[sig] = status
	}
	return got
}

func assertFlipped(t *testing.T, root string, want map[string]string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".verdict/state/1234/findings.json"))
	if err != nil {
		t.Fatalf("findings: %v", err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("findings decode: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("findings entries = %d, want 3 (%s)", len(entries), raw)
	}
	got := statusesBySig(entries)
	for sig, status := range want {
		if got[sig] != status {
			t.Errorf("findings: sig %s status = %q, want %q (all: %v)", sig, got[sig], status, got)
		}
	}
}

func TestInteractiveTriageConcurrentFlipsPreserved(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	hdrs := writeHeaders(server)
	payload := func(sig, status string) string {
		return `{"root":"` + rootID + `","bundle":"1234","sig":"` + sig +
			`","status":"` + status + `","rationale":"` + interactiveRationale + `"}`
	}
	for round := range 4 {
		awaitTriagePair(t, round, ts, hdrs, payload)
		assertFlipped(t, root, map[string]string{
			sigCrit: "false-positive",
			sigImp:  "addressed",
		})
	}
}

func awaitTriagePair(
	t *testing.T,
	round int,
	ts *httptest.Server,
	hdrs map[string]string,
	payload func(sig, status string) string,
) {
	t.Helper()
	type outcome struct {
		err    error
		status int
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	var wg sync.WaitGroup
	for _, req := range []struct{ sig, status string }{
		{sigCrit, "false-positive"},
		{sigImp, "addressed"},
	} {
		wg.Go(func() {
			<-start
			status, err := postConcurrent(ts, "/v1/triage",
				payload(req.sig, req.status), hdrs)
			results <- outcome{err: err, status: status}
		})
	}
	close(start)
	wg.Wait()
	close(results)
	for out := range results {
		if out.err != nil {
			t.Fatalf("round %d POST: %v", round, out.err)
		}
		if out.status != http.StatusOK {
			t.Fatalf("round %d POST = %d, want 200", round, out.status)
		}
	}
}

func assertOutsideUnchanged(t *testing.T, outside string, before map[string]string) {
	t.Helper()
	if after := snapshotState(t, outside); !maps.Equal(before, after) {
		t.Fatalf("the escape target changed:\nbefore: %v\nafter:  %v", before, after)
	}
	raw, err := os.ReadFile(filepath.Join(outside, ".verdict/state/1234/findings.json"))
	if err != nil {
		t.Fatalf("outside findings: %v", err)
	}
	if strings.Contains(string(raw), "false-positive") {
		t.Errorf("outside findings = %s, want no flip outside the root", raw)
	}
}

func TestInteractiveTriageRefusesSymlinkedStateEscape(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks are unavailable in this Windows test environment")
	}
	outside := t.TempDir()
	writeFixtureAt(t, outside, map[string]string{
		".verdict/state/1234/findings.json": "[" + finding(sigCrit, "open", "critical", "walked") + "]",
	})
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".verdict"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, ".verdict", "state"), filepath.Join(root, ".verdict", "state")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	ts, server := interactiveServer(t, testLayer(root, nil))
	rootID := rootIDOf(t, ts, bearer())
	payload := `{"root":"` + rootID + `","bundle":"1234","sig":"` + sigCrit +
		`","status":"false-positive","rationale":"` + interactiveRationale + `"}`
	before := snapshotState(t, outside)
	got := post(t, ts, "/v1/triage", payload, writeHeaders(server))
	if got.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 typed refusal (%s)", got.status, got.body)
	}
	if !strings.Contains(string(got.body), `"code": "bad-config"`) {
		t.Errorf("body = %s, want code bad-config", got.body)
	}
	assertOutsideUnchanged(t, outside, before)
}

func assertFileParity(t *testing.T, aPath, bPath string) {
	t.Helper()
	a, aErr := os.ReadFile(aPath)
	b, bErr := os.ReadFile(bPath)
	if os.IsNotExist(aErr) && os.IsNotExist(bErr) {
		return
	}
	if aErr != nil || bErr != nil {
		t.Fatalf("parity files: %v / %v", aErr, bErr)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("files differ:\nhttp:\n%s\nservice:\n%s", a, b)
	}
}
