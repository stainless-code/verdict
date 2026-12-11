package schemagen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

var publishedSemantics = map[string]string{
	"author.schema.json":        "0773058075a17e2d53e2d8c6a1bdfad2150bcb41a64c76e24ef4cc88cf4ef6d9",
	"excluded.schema.json":      "1c7e6952ebc53b1d27760617e410383e5f0757dd430280add64dea1935502aa4",
	"panel-plan.schema.json":    "db3d40e54a295475828201fe4fc4b7c550f943a9c914f3a1df4e06bd4855ac57",
	"panel.schema.json":         "cc9b5ddf39449f0ab03c0152bcb00f26a9d6754d326511a9c345391d4d012c25",
	"calibration.schema.json":   "053bb6495d947663278044fa75308c89e0b72a93b8dbc0c0e84710cf17357f85",
	"backtest.schema.json":      "9d61c62abb2d6cfc0310dd56bf266f1b7119d3c82a7077e034a0a712ff388d1c",
	"config.schema.json":        "5934e903d2d304d312ec16e0e4c4177e1edbc2599d67ae65b845a4b94c475a58",
	"controls.schema.json":      "aedf565818ff8e7b5522a55cbf7a4087929b8637574d54c8435bea8d880f596b",
	"corpus.schema.json":        "2dadbf27e8e690bbe43ba60d0f38173aadb02773dc9c737f3e41818509c057e4",
	"cost.schema.json":          "8e43b973a8f279c8fe34e8d35877682be8d0ebe17a0fc07c8cc0601ea6ca4172",
	"drain-dryrun.schema.json":  "1718a109cbe9f1e1f6401810ba90886655f8842194c496986d34fb6973a28032",
	"drain-replies.schema.json": "601cfd36687dab68e858aed5484fa2f654c5d2265da944fc1428753029eb8362",
	"drain.schema.json":         "4d6c53ff894bacb29bb07a0e7d79f209b398aa3e70f36d15547f40437d530295",
	"envelope.schema.json":      "00b9f148d046b1d98cd30c6fa3f45f4c44dd4df272fd5462cc799d9425984832",
	"findings.schema.json":      "29522c0d3191772e370a6effabeb925ae8643de74bbde70fd2f0c7bb486d0a8a",
	"post.schema.json":          "849d1c72b6708a2abc16e22a7dc83c88f24dfda803d5231bfd5e629aafc14627",
	"fixtures.schema.json":      "5fe1317e9dd785548552de0667a273dce8ac51333f060fab815f977ac059b1d3",
	"identity.schema.json":      "993b01b4c6891f2dc2e78454aac8bd2abaa8740c073bd5fc8124d4b47f7e68c9",
	"index.schema.json":         "6a107567d0432b17571099abf1aad24b53d80581fa3fda357eca6ad0abd49ec7",
	"lock.schema.json":          "3b2a1adc106af517eb2304a9dc7684bb715d2971be4645756b812970ba1dd810",
	"pack.schema.json":          "835b63fcb81fb9b27932f178c505d4e219504972d5bc8582ff8f94eb44085dec",
	"recipes.schema.json":       "de52a643fb93073e167e9ee23d7bac3b113ce3e58c3e57a2378b9a850929f072",
	"record.schema.json":        "e9b77c92f02f940c0d4f6481353576a7fe31336c06a651898f19ba14b123d92f",

	"review.schema.json":          "f678fe4490225175e3d31c2340aeb843ad0a06e618d69be528d870c4b58fdc95",
	"selected.schema.json":        "3a9edd147d5a55e19b6910a18deccb6147a8bef262bab0b109d4938746bdbfce",
	"threads.schema.json":         "d3c87f0c1b55c8568ff7750f5cffedecf4f8346210572795e69cc955448d0357",
	"threads-resolve.schema.json": "1ad4b592998d368dbf90a291846018c3e6928ba236e540951f202eabf531cab5",
	"usage.schema.json":           "95da162703b04193308f8c55cef95affefb4ecd278cc09e5ea3801e061be999e",
	"journal.schema.json":         "7354407e6e2ca5f7a450ee6136c52b4b4ac68afe9f4133718dcd5991ad5bedd9",
	"validation.schema.json":      "1a86ff6e84d7c0c9ef7b524f51105b50e1154feeb22e34cace42877bb87b41bb",
}

func TestGeneratedSchemasPreservePublishedSemantics(t *testing.T) {
	files, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(files) != len(publishedSemantics) {
		t.Fatalf("generated %d schemas, semantic baseline has %d", len(files), len(publishedSemantics))
	}
	for _, file := range files {
		checkSemantics(t, file)
	}
}

func checkSemantics(t *testing.T, file File) {
	t.Helper()
	want, ok := publishedSemantics[file.Name]
	if !ok {
		t.Errorf("%s has no semantic baseline", file.Name)
		return
	}
	got, err := semanticHash(file.Data)
	if err != nil {
		t.Fatalf("semantic hash %s: %v", file.Name, err)
	}
	if got != want {
		t.Errorf("%s changed published semantics; got %s, want %s (update the baseline only for an intentional schema change)", file.Name, got, want)
	}
}

func semanticHash(data []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:]), nil
}
