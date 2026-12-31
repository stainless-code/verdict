package readcommon

import (
	"os"
	"path/filepath"
	"testing"
)

func linkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no links here: %v", err)
	}
}

// A project can lie behind a linked folder; on macOS every temporary one does.
func TestTheMarkIsReadBehindALinkedFolder(t *testing.T) {
	t.Parallel()
	link := filepath.Join(t.TempDir(), "link")
	linkOrSkip(t, t.TempDir(), link)
	if err := WriteUnfinished(link, &Unfinished{Agent: "claude", StartedAt: "now"}); err != nil {
		t.Fatal(err)
	}
	if found := ReviewUnfinished(link); found == nil || !found.Running() || found.Agent != "claude" {
		t.Errorf("read %+v, want claude at work", found)
	}
	if err := ClearUnfinished(link); err != nil || ReviewUnfinished(link) != nil {
		t.Errorf("the mark is still there: %v", err)
	}
}

func TestAMarkThatIsALinkStillRefuses(t *testing.T) {
	t.Parallel()
	dir, elsewhere := t.TempDir(), t.TempDir()
	if err := WriteUnfinished(elsewhere, &Unfinished{Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	linkOrSkip(t, filepath.Join(elsewhere, UnfinishedFile), filepath.Join(dir, UnfinishedFile))
	if found := ReviewUnfinished(dir); found == nil || found.Running() {
		t.Errorf("read %+v, want a mark that cannot be read", found)
	}
}
