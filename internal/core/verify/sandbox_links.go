package verifycore

import (
	"io/fs"

	"github.com/stainless-code/verdict/internal/readcommon"
)

func sandboxHasLinks(path string, info fs.FileInfo) bool {
	return readcommon.HasHardLinks(path, info)
}
