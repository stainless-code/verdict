// Package release is the one verified-download path shared by `verdict
// upgrade` and the skill bootstrap: fetch a release archive, checksums.txt,
// and the sigstore bundle; verify the bundle with cosign when available
// (loud checksum-only fallback, VERDICT_REQUIRE_SIGNATURE=1 fails closed);
// verify the archive SHA-256; and extract only the expected binary into a
// caller-supplied staging directory.
//
// Every failure leaves the caller's target untouched: the package only
// writes into the download and stage directories it is given.
package release

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/childenv"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
	contract "github.com/stainless-code/verdict/release"
)

// Download limits and archive names.
const (
	maxAssetBytes     = 128 << 20
	downloadTimeout   = 2 * time.Minute
	checksumHexLength = 64
	commitHexLength   = 40
	binNameUnix       = "verdict"
	binNameWindows    = "verdict.exe"
	sigVerified       = "verified"
	sigChecksumOnly   = "checksum-only"
	filePermExec      = 0o755
	commandWaitDelay  = 10 * time.Second
	redirectBodyCap   = 4096
	slash             = "/"
)

// refuse codes surfaced to the CLI edge.
const (
	codeFetchFailed     = "download-failed"
	codeVerifyFailed    = "verify-failed"
	codeUnsupportedHost = "unsupported-platform"
)

// Request is one verified fetch. Version must be concrete (latest is
// resolved by [LatestVersion] first). BaseURL is the release download base
// without the version segment (VERDICT_DOWNLOAD_URL semantics).
type Request struct {
	Client           *http.Client
	RunCosign        func(context.Context, string, []string) ([]byte, error)
	Warn             func(string)
	Version          string
	GOOS             string
	GOARCH           string
	BaseURL          string
	DownloadDir      string
	StageDir         string
	Cosign           string
	RequireSignature bool
}

// Result is a verified archive plus the staged binary extracted from it.
type Result struct {
	Version     string
	ArchiveName string
	ArchivePath string
	Binary      string
	SHA256      string
	Signature   string
}

// contractDoc mirrors the frozen release/contract.json subset the verifier
// consumes.
type contractDoc struct { //nolint:govet // contract order documents the artifact table
	Archives        []archiveEntry `json:"archives"`
	Checksums       string         `json:"checksums"`
	SignatureBundle string         `json:"signatureBundle"`
	Commit          string         `json:"commit"`
	Repo            string         `json:"repo"`
	Binary          string         `json:"binary"`
	URLs            struct {
		ReleaseBase string `json:"releaseBase"`
	} `json:"urls"`
	Cosign struct {
		IdentityRegexp string `json:"identityRegexp"`
		Issuer         string `json:"issuer"`
		Trigger        string `json:"trigger"`
	} `json:"cosign"`
}

// archiveEntry is one os/arch row of the contract. Members is the archive
// allowlist: the binary plus the license/readme/notice files GoReleaser
// packs. install.sh and install.ps1 carry the same list as a literal, and
// release/contract_test.go fails when either drifts.
type archiveEntry struct { //nolint:govet // contract row order mirrors the JSON
	Members []string `json:"members"`
	Goos    string   `json:"goos"`
	Goarch  string   `json:"goarch"`
	File    string   `json:"file"`
}

// loadContract parses the embedded contract once.
var loadContract = sync.OnceValues(func() (contractDoc, error) {
	var doc contractDoc
	if err := json.Unmarshal(contract.ContractJSON(), &doc); err != nil {
		//nolint:errorlint // malformed embedded asset, not inspected
		return contractDoc{}, fmt.Errorf("release contract: %v", err)
	}
	if doc.Cosign.IdentityRegexp == "" || doc.Cosign.Issuer == "" {
		return contractDoc{}, jq.NewErr("release contract: cosign identity/issuer missing")
	}
	// The trigger is the pin that separates a push-triggered release run from
	// any other run of the same workflow: an empty value would silently drop
	// the argument and accept a dispatch-minted certificate.
	if doc.Cosign.Trigger == "" {
		return contractDoc{}, jq.NewErr("release contract: cosign workflow trigger missing")
	}
	if doc.Commit == "" {
		return contractDoc{}, jq.NewErr("release contract: build-commit asset missing")
	}
	return doc, nil
})

// DefaultBaseURL is the contract's release download base without the
// version segment (install.sh's REPO_BASE default).
func DefaultBaseURL() (string, error) {
	doc, err := loadContract()
	if err != nil {
		return "", err
	}
	base := strings.TrimSuffix(doc.URLs.ReleaseBase, "/v{version}")
	if base == doc.URLs.ReleaseBase {
		return "", jq.NewErr("release contract: releaseBase lacks the version placeholder")
	}
	return base, nil
}

// defaultLatestURL derives the Releases latest redirect from the contract.
func defaultLatestURL() (string, error) {
	doc, err := loadContract()
	if err != nil {
		return "", err
	}
	return "https://github.com/" + doc.Repo + "/releases/latest", nil
}

// LatestVersion resolves the release tag through the Releases redirect,
// never the rate-limited API. baseURL is empty for the canonical repo; a
// custom base uses its own /latest endpoint.
func LatestVersion(ctx context.Context, client *http.Client, baseURL string) (string, error) {
	latest, err := latestEndpoint(baseURL)
	if err != nil {
		return "", err
	}
	c := *clientOr(client)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latest, nil)
	if err != nil {
		return "", jq.Sealed("latest "+latest, err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", jq.Sealed("latest "+latest, err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only response; the status check owns the outcome
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, redirectBodyCap)); err != nil {
		return "", jq.Sealed("latest body", err)
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return "", jq.NewErrf("latest %s: HTTP %d (want a release redirect)", latest, resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		return "", jq.Sealed("latest redirect", err)
	}
	version := strings.TrimPrefix(path.Base(loc.Path), "v")
	if !ValidVersion(version) {
		return "", jq.NewErrf("could not parse a version from the latest redirect: %s", loc)
	}
	return version, nil
}

// latestEndpoint picks the canonical or custom latest URL.
func latestEndpoint(baseURL string) (string, error) {
	if strings.TrimSpace(baseURL) == "" {
		return defaultLatestURL()
	}
	base, err := DefaultBaseURL()
	if err != nil {
		return "", err
	}
	if strings.TrimRight(baseURL, "/") == base {
		return defaultLatestURL()
	}
	return strings.TrimRight(baseURL, "/") + "/latest", nil
}

// FetchVerify downloads and verifies one archive and extracts its binary
// into Request.StageDir. The returned refusals carry installer-shaped
// messages ("SHA-256 mismatch", "signature verification failed").
func FetchVerify(ctx context.Context, req *Request) (Result, *core.RefusalError) {
	doc, asset, version, ref := resolveAsset(req)
	if ref != nil {
		return Result{}, ref
	}
	dirs, ref := prepareDirs(req)
	if ref != nil {
		return Result{}, ref
	}
	src, ref := sourceFrom(req, &doc, asset, version, dirs)
	if ref != nil {
		return Result{}, ref
	}
	if ref := downloadAssets(ctx, req, src); ref != nil {
		return Result{}, ref
	}
	return check(ctx, req, &doc, src)
}

// resolveAsset validates the platform/version against the contract.
func resolveAsset(req *Request) (contractDoc, archiveEntry, string, *core.RefusalError) {
	doc, err := loadContract()
	if err != nil {
		return contractDoc{}, archiveEntry{}, "", refuse(codeFetchFailed, err.Error())
	}
	asset, ok := assetFor(&doc, req.GOOS, req.GOARCH)
	if !ok {
		return contractDoc{}, archiveEntry{}, "", refuse(codeUnsupportedHost,
			fmt.Sprintf("unsupported platform %s/%s (supported: darwin/linux/windows, amd64/arm64)", req.GOOS, req.GOARCH))
	}
	version := strings.TrimPrefix(req.Version, "v")
	if !ValidVersion(version) {
		return contractDoc{}, archiveEntry{}, "", refuse(codeFetchFailed, "bad version: "+req.Version+" (use X.Y.Z or vX.Y.Z)")
	}
	return doc, asset, version, nil
}

// dirs carries the two caller-supplied working directories.
type dirs struct {
	download string
	stage    string
}

// prepareDirs creates the download and stage directories.
func prepareDirs(req *Request) (dirs, *core.RefusalError) {
	if req.DownloadDir == "" {
		return dirs{}, refuse(codeFetchFailed, "no download directory")
	}
	d := dirs{download: req.DownloadDir, stage: req.StageDir}
	if d.stage == "" {
		d.stage = d.download
	}
	for _, dir := range []string{d.download, d.stage} {
		if err := storepath.MkdirAll(dir, filePermExec); err != nil {
			return dirs{}, refuse(codeFetchFailed, jq.Sealed("create "+dir, err).Error())
		}
	}
	return d, nil
}

// source is the concrete set of URLs and local paths for one release.
type source struct {
	Version   string
	Archive   string
	Checksums string
	Bundle    string
	Commit    string
	BaseURL   string
	Members   []string
	BundleOK  bool
	CommitOK  bool
}

// sourceFrom joins the contract names onto the download base.
func sourceFrom(req *Request, doc *contractDoc, asset archiveEntry, version string, dirs dirs) (*source, *core.RefusalError) {
	base := strings.TrimRight(req.BaseURL, slash)
	if base == "" {
		var err error
		if base, err = DefaultBaseURL(); err != nil {
			return nil, refuse(codeFetchFailed, err.Error())
		}
	}
	name := strings.ReplaceAll(asset.File, "{version}", version)
	return &source{
		Version:   version,
		Archive:   filepath.Join(dirs.download, name),
		Checksums: filepath.Join(dirs.download, doc.Checksums),
		Bundle:    filepath.Join(dirs.download, doc.SignatureBundle),
		Commit:    filepath.Join(dirs.download, doc.Commit),
		BaseURL:   base + "/v" + version + "/",
		Members:   asset.Members,
	}, nil
}

// downloadAssets fetches the archive, checksums, build commit, and (best
// effort) bundle.
func downloadAssets(ctx context.Context, req *Request, src *source) *core.RefusalError {
	client := clientOr(req.Client)
	if err := download(ctx, client, src.BaseURL+filepath.Base(src.Archive), src.Archive); err != nil {
		return refuse(codeFetchFailed, "download failed: "+err.Error())
	}
	if err := download(ctx, client, src.BaseURL+filepath.Base(src.Checksums), src.Checksums); err != nil {
		return refuse(codeFetchFailed, "download failed: "+err.Error())
	}
	src.CommitOK = download(ctx, client, src.BaseURL+filepath.Base(src.Commit), src.Commit) == nil
	src.BundleOK = download(ctx, client, src.BaseURL+filepath.Base(src.Bundle), src.Bundle) == nil
	return nil
}

// check verifies the signature and checksum, then extracts the binary.
func check(ctx context.Context, req *Request, doc *contractDoc, src *source) (Result, *core.RefusalError) {
	signature, ref := verifySignature(ctx, req, doc, src)
	if ref != nil {
		return Result{}, ref
	}
	name := filepath.Base(src.Archive)
	sum, err := expectedSum(src.Checksums, name)
	if err != nil {
		return Result{}, refuse(codeVerifyFailed, err.Error())
	}
	actual, err := fileSHA256(src.Archive)
	if err != nil {
		return Result{}, refuse(codeVerifyFailed, err.Error())
	}
	if !strings.EqualFold(actual, sum) {
		return Result{}, refuse(codeVerifyFailed,
			fmt.Sprintf("SHA-256 mismatch for %s (expected %s, got %s); nothing installed", name, sum, actual))
	}
	binary := filepath.Join(filepath.Dir(src.Archive), binaryName(req.GOOS))
	extracted, err := extractBinary(src.Archive, filepath.Dir(binary), binaryName(req.GOOS), src.Members)
	if err != nil {
		_ = storepath.Remove(binary) // no partial binary survives a refusal
		return Result{}, refuse(codeVerifyFailed, err.Error())
	}
	return Result{
		Version:     src.Version,
		ArchiveName: name,
		ArchivePath: src.Archive,
		Binary:      extracted,
		SHA256:      actual,
		Signature:   signature,
	}, nil
}

// verifySignature applies the installer policy: the release build commit is
// required, cosign present means the bundle is mandatory and pinned to that
// commit and to a push-triggered run so another run of the same workflow (a
// workflow_dispatch, say) cannot sign for this release, and absent cosign
// warns loudly unless VERDICT_REQUIRE_SIGNATURE=1.
func verifySignature(ctx context.Context, req *Request, doc *contractDoc, src *source) (string, *core.RefusalError) {
	commit, err := buildCommit(src)
	if err != nil {
		return "", refuse(codeVerifyFailed, err.Error())
	}
	cosign := cosignPath(req)
	if cosign == "" {
		return checksumOnly(req)
	}
	if !src.BundleOK {
		return "", refuse(codeVerifyFailed, "cosign is installed but the sigstore bundle is missing; refusing an unverified install")
	}
	args := []string{
		"verify-blob", "--bundle", src.Bundle,
		"--certificate-identity-regexp", doc.Cosign.IdentityRegexp,
		"--certificate-oidc-issuer", doc.Cosign.Issuer,
		"--certificate-github-workflow-trigger", doc.Cosign.Trigger,
		"--certificate-github-workflow-sha", commit, src.Checksums,
	}
	out, err := runCosign(ctx, req, cosign, args)
	if err != nil {
		detail := firstLine(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return "", refuse(codeVerifyFailed, "signature verification failed: "+detail)
	}
	return sigVerified, nil
}

const unpinned = "release v%s does not publish its build commit; refusing an unpinned install"

// buildCommit reads the release's published build commit.
func buildCommit(src *source) (string, error) {
	name := filepath.Base(src.Commit)
	raw, err := os.ReadFile(src.Commit)
	if err != nil || !src.CommitOK {
		return "", jq.NewErrf(unpinned, src.Version)
	}
	sha := strings.ToLower(strings.TrimSpace(string(raw)))
	if len(sha) != commitHexLength || !isHex(sha) {
		return "", jq.NewErrf("%s is not a full %d-character commit SHA; refusing an unpinned install",
			name, commitHexLength)
	}
	return sha, nil
}

// checksumOnly is the loud fallback and the fail-closed requirement.
func checksumOnly(req *Request) (string, *core.RefusalError) {
	if req.RequireSignature {
		return "", refuse(codeVerifyFailed, "VERDICT_REQUIRE_SIGNATURE=1 but cosign is not installed; nothing installed")
	}
	if req.Warn != nil {
		req.Warn("WARNING: cosign not found; verifying SHA-256 only (VERDICT_REQUIRE_SIGNATURE=1 fails closed).")
	}
	return sigChecksumOnly, nil
}

// cosignPath resolves an executable cosign from the override or PATH.
func cosignPath(req *Request) string {
	if req.Cosign != "" {
		if info, err := os.Stat(req.Cosign); err == nil && !info.IsDir() {
			return req.Cosign
		}
	}
	if found, err := exec.LookPath("cosign"); err == nil {
		return found
	}
	return ""
}

// runCosign invokes the verifier, or the injected runner in tests.
func runCosign(ctx context.Context, req *Request, cosign string, args []string) ([]byte, error) {
	if req.RunCosign != nil {
		return req.RunCosign(ctx, cosign, args)
	}
	cmd := exec.CommandContext(ctx, cosign, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.WaitDelay = commandWaitDelay
	if err := childenv.Apply(cmd); err != nil {
		return []byte(err.Error()), jq.Sealed("cosign", err)
	}
	out, err := cmd.Output()
	if err != nil {
		return []byte(stderr.String()), jq.Sealed("cosign", err)
	}
	return out, nil
}

// assetFor finds the contract row for the running platform.
func assetFor(doc *contractDoc, goos, goarch string) (archiveEntry, bool) {
	for _, a := range doc.Archives {
		if a.Goos == goos && a.Goarch == goarch {
			return a, true
		}
	}
	return archiveEntry{}, false
}

// binaryName is the archive member the installer extracts per platform.
func binaryName(goos string) string {
	if goos == "windows" {
		return binNameWindows
	}
	return binNameUnix
}

// download fetches rawURL into dst, capping the body at maxAssetBytes.
func download(ctx context.Context, client *http.Client, rawURL, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return jq.Sealed("GET "+rawURL, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return jq.Sealed("GET "+rawURL, err)
	}
	defer func() { _ = resp.Body.Close() }() // the body's fate is the copy below
	if resp.StatusCode != http.StatusOK {
		return jq.NewErrf("GET %s: HTTP %d", rawURL, resp.StatusCode)
	}
	body := io.LimitReader(resp.Body, maxAssetBytes+1)
	file, err := os.Create(dst)
	if err != nil {
		return jq.Sealed("create "+dst, err)
	}
	written, copyErr := io.Copy(file, body)
	closeErr := file.Close()
	if copyErr != nil {
		return jq.Sealed("write "+dst, copyErr)
	}
	if closeErr != nil {
		return jq.Sealed("write "+dst, closeErr)
	}
	if written > maxAssetBytes {
		_ = storepath.Remove(dst) // oversize cleanup; the size error rules
		return jq.NewErrf("%s exceeds the %d-byte download cap", rawURL, maxAssetBytes)
	}
	return nil
}

// expectedSum returns the checksums.txt SHA-256 for name.
func expectedSum(checksumsPath, name string) (string, error) {
	raw, err := os.ReadFile(checksumsPath)
	if err != nil {
		return "", jq.Sealed("read checksums", err)
	}
	return sumFor(string(raw), name)
}

// sumFor scans one checksums.txt document for name.
func sumFor(contents, name string) (string, error) {
	for line := range strings.SplitSeq(contents, "\n") {
		sum, ok, err := sumFromLine(line, name)
		if err != nil {
			return "", err
		}
		if ok {
			return sum, nil
		}
	}
	return "", jq.NewErr("checksums.txt has no entry for " + name)
}

// sumFromLine parses one checksums.txt line for name.
func sumFromLine(line, name string) (string, bool, error) {
	fields := strings.Fields(line)
	if len(fields) < 2 || strings.TrimPrefix(fields[1], "*") != name {
		return "", false, nil
	}
	sum := strings.ToLower(fields[0])
	if len(sum) != checksumHexLength || !isHex(sum) {
		return "", false, jq.NewErrf("checksums.txt has no valid entry for %s", name)
	}
	return sum, true, nil
}

// fileSHA256 streams the archive hash.
func fileSHA256(archivePath string) (string, error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return "", jq.Sealed("open "+archivePath, err)
	}
	defer func() { _ = file.Close() }() // read-only handle; the hash error rules
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", jq.Sealed("hash "+archivePath, err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// extractBinary opens archivePath (tar.gz or zip) and writes only the
// expected binary into stageDir. Anything but the contract's member list is
// refused, so a tampered archive never gets a free pass.
func extractBinary(archivePath, stageDir, binary string, members []string) (string, error) {
	if strings.HasSuffix(archivePath, ".zip") {
		return extractZip(archivePath, stageDir, binary, members)
	}
	return extractTarGz(archivePath, stageDir, binary, members)
}

// allowedMember reports whether an archive member is part of the contract.
func allowedMember(name string, members []string) bool {
	return slices.Contains(members, name)
}

// checkMember refuses unexpected or non-regular members.
func checkMember(name string, members []string, regular bool) error {
	if !allowedMember(name, members) {
		return jq.NewErrf("archive has unexpected member(s): %s", name)
	}
	if !regular {
		return jq.NewErrf("archive member %s is not a regular file", name)
	}
	return nil
}

// extractTarGz extracts the binary from a tar.gz archive.
func extractTarGz(archivePath, stageDir, binary string, members []string) (string, error) {
	file, err := os.Open(archivePath)
	if err != nil {
		return "", jq.Sealed("open archive", err)
	}
	defer func() { _ = file.Close() }() // read-only handle; extraction errors rule
	gz, err := gzip.NewReader(file)
	if err != nil {
		return "", jq.Sealed("not a valid tar.gz archive", err)
	}
	defer func() { _ = gz.Close() }() // gzip reader has no recovery path; extraction owns the outcome
	dst := filepath.Join(stageDir, binary)
	found, err := walkTar(tar.NewReader(gz), dst, binary, members)
	if err != nil {
		return "", err
	}
	if !found {
		return "", jq.NewErr("archive does not contain the verdict binary")
	}
	return dst, nil
}

// walkTar extracts the binary member while validating the rest.
//
//nolint:revive // the archive walk is the algorithm
func walkTar(tr *tar.Reader, dst, binary string, members []string) (bool, error) {
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return false, jq.Sealed("read archive", err)
		}
		if err := consumeTarMember(tr, hdr, dst, binary, members); err != nil {
			return false, err
		}
		if hdr.Name == binary {
			found = true
		}
	}
}

// consumeTarMember validates and extracts one tar member.
func consumeTarMember(tr *tar.Reader, hdr *tar.Header, dst, binary string, members []string) error {
	if err := checkMember(hdr.Name, members, hdr.Typeflag == tar.TypeReg); err != nil {
		return err
	}
	if hdr.Name != binary {
		return nil
	}
	return writeMember(dst, tr)
}

// extractZip extracts the binary from a zip archive (Windows releases).
func extractZip(archivePath, stageDir, binary string, members []string) (string, error) {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", jq.Sealed("not a valid zip archive", err)
	}
	defer func() { _ = zr.Close() }() // read-only archive; extraction owns the outcome
	dst := filepath.Join(stageDir, binary)
	found, err := walkZip(zr.File, dst, binary, members)
	if err != nil {
		return "", err
	}
	if !found {
		return "", jq.NewErr("archive does not contain the verdict binary")
	}
	return dst, nil
}

// walkZip extracts the binary member while validating the rest.
func walkZip(files []*zip.File, dst, binary string, members []string) (bool, error) {
	found := false
	for _, member := range files {
		extracted, err := consumeZipMember(member, dst, binary, members)
		if err != nil {
			return false, err
		}
		if extracted {
			found = true
		}
	}
	return found, nil
}

// consumeZipMember validates and extracts one zip member.
func consumeZipMember(member *zip.File, dst, binary string, members []string) (bool, error) {
	if err := checkMember(member.Name, members, member.Mode().IsRegular()); err != nil {
		return false, err
	}
	if member.Name != binary {
		return false, nil
	}
	src, err := member.Open()
	if err != nil {
		return false, jq.Sealed("read archive member", err)
	}
	err = writeMember(dst, src)
	_ = src.Close() // the member read is done; writeMember's error rules
	if err != nil {
		return false, err
	}
	return true, nil
}

// writeMember writes one extracted file 0755, fsyncs, and closes it.
func writeMember(dst string, src io.Reader) error {
	file, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, filePermExec)
	if err != nil {
		return jq.Sealed("create "+dst, err)
	}
	if _, err := io.Copy(file, io.LimitReader(src, maxAssetBytes)); err != nil {
		_ = file.Close() // copy error rules; close adds nothing
		return jq.Sealed("extract "+dst, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close() // sync error rules
		return jq.Sealed("sync "+dst, err)
	}
	if err := file.Close(); err != nil {
		return jq.Sealed("close "+dst, err)
	}
	return nil
}

// ValidVersion matches the installer's accepted version alphabet.
func ValidVersion(v string) bool {
	if v == "" {
		return false
	}
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z',
			r == '.', r == '+', r == '-':
		default:
			return false
		}
	}
	return true
}

// isHex reports a lowercase hex string.
func isHex(s string) bool {
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return true
}

// firstLine returns the first non-empty output line.
func firstLine(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// refuse builds the typed refusal.
func refuse(code, message string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf("%s", message)}
}

// clientOr returns the injected client or a hardened default.
func clientOr(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return &http.Client{Timeout: downloadTimeout}
}
