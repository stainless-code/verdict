package verifycore

import (
	"os"
	"testing"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
)

// manyTries lets a launch outlast what other programs do meanwhile in the
// user's cache directory, where a sandbox test keeps its home: the sandbox
// hides the real temporary folder. The sandbox binds that directory back entry
// by entry, so a change there ends a try. A test of the shipped number sets it.
const manyTries = 60

func TestMain(m *testing.M) {
	hostsandbox.TriesForTest(manyTries)
	os.Exit(testenv.Main(m))
}
