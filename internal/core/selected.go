package core

// SelectedFile is a bundle's reaction-scoped fix selection: the finding sigs
// whose posted root review comment carries a human 👍.
type SelectedFile struct {
	SchemaVersion string   `enum:"1"           json:"schema_version"`
	Repo          string   `json:"repo"`
	Pr            string   `json:"pr"`
	HeadSHA       string   `json:"head_sha"`
	SelectedAt    string   `json:"selected_at"`
	Sigs          []string `json:"sigs"`
}
