package postcore

import (
	"strings"

	"github.com/stainless-code/verdict/internal/readcommon"
)

// ghThreadsKey scripts the first page of the shared GitHub thread read.
func ghThreadsKey(pr string) string {
	return "gh\x00" + strings.Join(readcommon.ReviewThreadsArgv("acme", "app", pr, ""), "\x00")
}
