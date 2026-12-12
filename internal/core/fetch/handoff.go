package fetchcore

import (
	"os"

	skillfs "github.com/stainless-code/verdict"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func bundleFacts(dir string) skillfs.HandoffFacts {
	return skillfs.HandoffFacts{
		Chunked:      hasChunkManifest(dir),
		PriorThreads: threadscore.CountFile(dir+suffixThreadsJSON) > 0,
		KB:           nonEmptyFile(dir + suffixKBTxt),
		Lenses:       nonEmptyFile(dir + suffixLensesTxt),
		Context:      nonEmptyFile(dir + "/context.txt"),
		Spec:         hasSpecSource(dir),
	}
}

func hasSpecSource(dir string) bool {
	for _, entry := range readcommon.ContextEntries(dir) {
		if entry.Role == contextRoleSpec {
			return true
		}
	}
	return false
}

func hasChunkManifest(dir string) bool {
	info, err := os.Stat(dir + suffixChunkManifest)
	return err == nil && info.Mode().IsRegular()
}

func nonEmptyFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}
