// Package core is verdict's private domain boundary: the typed
// request/response contracts shared by every transport, the single refusal
// type, the injected runtime, and the wire shapes the published schemas are
// generated from.
package core

// FlagOn and FlagOff are the two spellings of a boolean-valued setting.
const (
	FlagOn  = "true"
	FlagOff = "false"
)

// Color and output enum spellings.
const (
	ColorAuto   = "auto"
	ColorAlways = "always"
	ColorNever  = "never"
	FormatJSON  = "json"
	FormatText  = "text"
)

// Attribution tiers for publish.attribution.
const (
	AttributionOff     = "off"
	AttributionProduct = "product"
	AttributionFull    = "full"
)

// Product and maker constants for the footer.
const (
	DefaultProductURL = "https://stainless-code.com/verdict"
	DefaultMakerURL   = "https://stainless-code.com"
	DefaultMakerName  = "Stainless Code"
	FooterDivider     = "<!-- verdict-footer -->"
)

// MovedSectionHeading titles the body section for anchors moved out of the
// reviewed hunks.
const MovedSectionHeading = "### ℹ️ Unanchored observations"

// VersionUnknown is the version reported by builds with no release metadata.
const VersionUnknown = "0.0.0-unknown"

// Effective holds the resolved presentation knobs as "true"/"false"/enum
// strings.
type Effective struct {
	Compact                string
	Color                  string
	PublishFooter          string
	PublishAttribution     string
	PublishAttributionText string
	PublishCopyright       string
	PublishLogo            string
	PublishLogoURL         string
	PublishOverview        string
	DiagramsStructural     string
	DiagramsAnchored       string
	PublishFixPrompt       string
}

// Defaults returns the knob values every verb starts from.
func Defaults() Effective {
	return Effective{
		Compact:                FlagOff,
		Color:                  ColorAuto,
		PublishFooter:          FlagOn,
		PublishAttribution:     AttributionProduct,
		PublishAttributionText: "",
		PublishCopyright:       "",
		PublishLogo:            FlagOn,
		PublishLogoURL:         "https://raw.githubusercontent.com/stainless-code/verdict/main/apps/docs/public/logo.svg",
		PublishOverview:        FlagOn,
		DiagramsStructural:     FlagOn,
		DiagramsAnchored:       FlagOff,
		PublishFixPrompt:       FlagOn,
	}
}

// StructuralTopology reports whether a body carries the computed topology.
func (e *Effective) StructuralTopology() bool {
	return e.PublishOverview == FlagOn && e.DiagramsStructural == FlagOn
}

// AnchoredDiagram reports whether a body carries the agent's behavioral
// diagram.
func (e *Effective) AnchoredDiagram() bool {
	return e.DiagramsAnchored == FlagOn
}

// GlobalForces carries the flag-layer overrides from the global strip.
type GlobalForces struct {
	PublishLogoURLForce       string
	PublishOverviewForce      string
	ColorForce                string
	PublishFooterForce        string
	PublishAttributionForce   string
	PublishAttributionText    string
	CompactForce              string
	PublishCopyright          string
	OutputForce               string
	PublishLogoForce          string
	DiagramsStructuralForce   string
	DiagramsAnchoredForce     string
	PublishFixPromptForce     string
	PublishLogoURLSet         bool
	PublishCopyrightSet       bool
	PublishAttributionTextSet bool
}
