package core

import (
	"reflect"

	"github.com/stainless-code/verdict/internal/jq"
)

// ValidationReceipt is the tool-produced deep-validation record for one
// plan group: the command actually executed, its real status, and the
// run/group/head identity it is bound to. It is written by verify, never
// by the reviewed agent, and a receipt for another run, group, or head
// never certifies this one.
type ValidationReceipt struct { //nolint:govet // field order is the published property order
	SchemaVersion string `json:"schema_version"`
	Run           string `json:"run"`
	InputsSHA256  string `json:"inputs_sha256"`
	Group         string `json:"group"`
	ReviewedHead  string `json:"reviewed_head"`
	// Tree is the tree id of the content the command ran on, proven equal to
	// the reviewed commit's tree before it ran.
	Tree       string `json:"tree"`
	RepoRoot   string `json:"repo_root"`
	Command    string `json:"command"`
	At         string `json:"at"`
	OutputTail string `json:"output_tail"`
	Exit       int    `json:"exit"`
	TimedOut   bool   `json:"timed_out"`
	Sandboxed  bool   `json:"sandboxed,omitempty"`
	Status     string `json:"status"`
	Failure    string `json:"failure,omitempty"`
	Passed     bool   `json:"passed"`
	// SandboxMechanism names the wrapper (bwrap, sandbox-exec, or the
	// network-only unshare-net) so a receipt never reads network isolation as
	// the full shape. Sandboxed is true only for bwrap and sandbox-exec.
	SandboxMechanism string `json:"sandbox_mechanism,omitempty"`
	// Shared lists, sorted, the gitignored directories verify.share exposed
	// to the command from the checkout: content outside Tree the outcome may
	// depend on. They were read-only only when the run had the full sandbox
	// (Sandboxed); otherwise each was a writable link. Absent means a clean
	// snapshot.
	Shared []string `json:"shared,omitempty"`
	// EnvAllowlist lists, sorted, the environment variable names the run
	// passed to the command on top of the default allowlist.
	EnvAllowlist []string `json:"env_allowlist,omitempty"`
}

// The verify statuses: what one run, or one recorded claim, is worth now.
const (
	// VerifyFreshPass is a run that exited 0, on the content it names.
	VerifyFreshPass = "fresh-pass"
	// VerifyFail is a run that exited nonzero, timed out, or could not be
	// certified.
	VerifyFail = "fail"
	// VerifyStale is a recorded result for content that has since moved: never
	// a pass.
	VerifyStale = "stale"
	// VerifyUnproven is a patch.json outcome no receipt backs.
	VerifyUnproven = "unproven"
)

// VerifyRun is one row of verify-history.json: a command verify ran, or a
// re-run that found its content moved and ran nothing (status stale).
type VerifyRun struct { //nolint:govet // field order is the published property order
	At      string `json:"at"`
	Group   string `json:"group,omitempty"`
	Command string `json:"command"`
	Sig     string `json:"sig,omitempty"`
	// Tree is empty only on a stale row of a group the plan no longer has.
	Tree   string `json:"tree"`
	Status string `json:"status"`
	// Rerun marks a row verify --rerun appended.
	Rerun bool `json:"rerun,omitempty"`
	// Exit is absent on a stale row: nothing ran.
	Exit     *int `json:"exit,omitempty"`
	TimedOut bool `json:"timed_out,omitempty"`
	// The posture of the run, as the receipt records it; absent on a stale row.
	Sandboxed        bool   `json:"sandboxed,omitempty"`
	SandboxMechanism string `json:"sandbox_mechanism,omitempty"`
	// SandboxUnixSockets is true when the operator's allowance opened unix
	// sockets to the wrapper, which only the history records. Absent means
	// shut, so --rerun opens none.
	SandboxUnixSockets bool     `json:"sandbox_unix_sockets,omitempty"`
	EnvAllowlist       []string `json:"env_allowlist,omitempty"`
	Shared             []string `json:"shared,omitempty"`
}

// VerifyHistory is verify-history.json: the bundle's recorded runs, oldest
// first, and how many older ones the cap has dropped.
type VerifyHistory struct { //nolint:govet // field order is the published property order
	SchemaVersion string      `json:"schema_version"`
	Dropped       int         `json:"dropped"`
	Runs          []VerifyRun `json:"runs"`
}

// VerifyCheck is one recorded check's outcome under verify --rerun.
type VerifyCheck struct { //nolint:govet // field order is the published property order
	// Group is the deep plan group; absent for the patch path.
	Group   string `json:"group,omitempty"`
	Command string `json:"command"`
	Status  string `enum:"fresh-pass|fail|stale" json:"status"`
	// Exit is absent when status is stale: nothing ran.
	Exit     *int `json:"exit,omitempty"`
	TimedOut bool `json:"timedOut,omitempty"`
	// Tree is the content tree here now; RecordedTree is the one the recorded
	// run tested.
	Tree             string `json:"tree,omitempty"`
	RecordedTree     string `json:"recordedTree"`
	SandboxMechanism string `json:"sandboxMechanism,omitempty"`
	// Stale says why nothing ran.
	Stale string `json:"stale,omitempty"`
	// PostureDiffers lists how this run's posture differs from the recorded
	// one; never broader.
	PostureDiffers []string `json:"postureDiffers,omitempty"`
}

// VerifyReceipt is the tool-only record of one patch-path verify run: the
// command verify executed, the finding sig patch.json named, its real exit
// and timeout, and the tree id of the content it ran on. Only verify writes it
// (verify-receipt.json beside patch.json); record and post read it, and never
// patch.json, to decide whether a VERIFIED claim was observed. Tree is absent
// when verify could not snapshot the content (not a git checkout).
type VerifyReceipt struct { //nolint:govet // field order is the published property order
	SchemaVersion string `json:"schema_version"`
	Command       string `json:"command"`
	Sig           string `json:"sig,omitempty"`
	Tree          string `json:"tree,omitempty"`
	At            string `json:"at"`
	// Shared lists, sorted, the gitignored directories verify.share exposed
	// to the command from the checkout: content outside Tree the outcome may
	// depend on. They were read-only only when the run had the full sandbox
	// (Sandboxed); otherwise each was a writable link. Absent means a clean
	// snapshot.
	Shared []string `json:"shared,omitempty"`
	// Sandboxed is true only for bwrap and sandbox-exec; SandboxMechanism
	// names the wrapper, absent when the command ran unwrapped; EnvAllowlist
	// lists, sorted, the names passed on top of the default allowlist.
	Sandboxed        bool     `json:"sandboxed,omitempty"`
	SandboxMechanism string   `json:"sandbox_mechanism,omitempty"`
	EnvAllowlist     []string `json:"env_allowlist,omitempty"`
	Exit             int      `json:"exit"`
	TimedOut         bool     `json:"timed_out"`
}

// VerifyData is the verify verb's --json data profile. Field order is the
// published order.
type VerifyData struct { //nolint:govet // field order is the published property order
	// Exit is -1 when Status is stale: no command ran.
	Exit       int    `json:"exit"`
	TimedOut   bool   `json:"timedOut"`
	OutputTail string `json:"outputTail"`
	Patch      string `json:"patch"`
	Group      string `json:"group,omitempty"`
	Head       string `json:"head,omitempty"`
	// Tree is the tree id of the content the command ran on, the binding a
	// receipt carries; absent when verify could not snapshot it.
	Tree      string `json:"tree,omitempty"`
	Receipt   string `json:"receipt,omitempty"`
	Sandboxed bool   `json:"sandboxed,omitempty"`
	// SandboxMechanism names the wrapper, so a --json reader can tell the full
	// bwrap/sandbox-exec sandbox (Sandboxed true) from the network-only
	// unshare-net opt-in (Sandboxed absent). Absent means no wrapper ran.
	SandboxMechanism string `json:"sandboxMechanism,omitempty"`
	// Shared lists, sorted, the gitignored directories verify.share exposed
	// to the command from the checkout, read-only only when Sandboxed; absent
	// when the snapshot was clean.
	Shared []string `json:"shared,omitempty"`
	// Status is fresh-pass, fail, or stale; under --rerun the worst of Checks
	// (fail, then stale).
	Status string `enum:"fresh-pass|fail|stale" json:"status,omitempty"`
	// Checks is one row per recorded check; --rerun only.
	Checks []VerifyCheck `json:"checks,omitempty"`
}

// Wire renders the data object in wire order.
func (d *VerifyData) Wire() *jq.Obj {
	return structObj(reflect.ValueOf(d).Elem())
}
