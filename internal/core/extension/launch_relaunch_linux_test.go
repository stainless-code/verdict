package extensioncore_test

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
)

// TestBwrapMakesAScanAgainThatEndedBeforeTheProgramStarted proves a launch
// bubblewrap failed on a mount, as it does for an entry the host removed
// between its look and its mount, is made again with the request the first
// one never read, and is not the program's own failure.
func TestBwrapMakesAScanAgainThatEndedBeforeTheProgramStarted(t *testing.T) {
	requireSandbox(t)
	bwrapPath, err := osexec.LookPath("bwrap")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	launches := filepath.Join(dir, "launches")
	// Only the program's own launch carries the limits script's name.
	shim := `#!/bin/sh
case " $* " in
*" verdict-limits "*)
	n=0
	[ -f '` + launches + `' ] && read -r n < '` + launches + `'
	n=$((n+1))
	echo "$n" > '` + launches + `'
	if [ "$n" = 1 ]; then
		echo "bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: Unable to mount source on destination: No such file or directory" >&2
		exit 1
	fi
	;;
esac
exec '` + bwrapPath + `' "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ext := fixture(t, `request=$(cat)
case $request in
*'"type":"request"'*) printf '%s\n' '`+hello+`' '{"type":"result","status":"complete","candidates":[]}' ;;
esac`)
	got, err := host(t, "").Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatalf("scan = %v, want the program's answer to the request", err)
	}
	if got.Status != extensioncore.StatusComplete {
		t.Errorf("status = %q, want complete", got.Status)
	}
	raw, err := os.ReadFile(launches)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := strconv.Atoi(strings.TrimSpace(string(raw))); n != 2 { //nolint:errcheck // a count that does not parse is not 2
		t.Errorf("launches = %q, want 2: the failed one and the one made again", raw)
	}
}
