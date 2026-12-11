package core

// Presence is one adapter-owned Has* bit distinguishing an absent optional
// flag from an explicitly empty value.
type Presence struct { //nolint:govet // the row reads name/value/flag; alignment is irrelevant
	Name  string
	Value string
	Flag  *bool
}

// PresenceDeriver is implemented by flag structs that carry derived Has*
// bits.
type PresenceDeriver interface {
	Presences() []Presence
}

// DerivePresences applies one flag type's presence table in place.
func DerivePresences(p PresenceDeriver) {
	for _, entry := range p.Presences() {
		*entry.Flag = entry.Value != ""
	}
}
