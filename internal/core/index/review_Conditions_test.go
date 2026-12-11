package indexcore

import "testing"

func TestReviewConditions(t *testing.T) {
	t.Parallel()
	assertRows(t, reviewRows("import * as m from './saver'; if (m) { m.save(v); }", langTypeScript), []Row{{Path: "uses", Line: 1, Kind: KindMethod, Resolution: "lexical", Language: string(langTypeScript)}})
}

func TestReviewWhile(t *testing.T) {
	t.Parallel()
	assertRows(t, reviewRows("import * as m from './saver'; while (m) { m.save(v); }", langTypeScript), []Row{{Path: "uses", Line: 1, Kind: KindMethod, Resolution: "lexical", Language: string(langTypeScript)}})
}
