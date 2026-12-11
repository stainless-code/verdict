package core

// SettingsTopKeys lists every top-level key the operator settings file
// accepts.
func SettingsTopKeys() []string {
	return []string{
		"$schema", "output", "layout", "color", "publish",
		"review", "spend", "privacy", "packs", "agents", "sandbox",
		"extensions",
	}
}
