package reportcore

import (
	"context"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	"github.com/stainless-code/verdict/internal/evidence"
)

// PolicyReplay is one stored bundle decided under both its captured policy
// and a candidate policy.
type PolicyReplay struct {
	Captured  Decision `json:"captured"`
	Candidate Decision `json:"candidate"`
}

// Decision is the gate and approval one policy produces over a stored bundle.
type Decision struct {
	Reason     string               `json:"reason,omitempty"`
	Dimensions []core.GateDimension `json:"dimensions,omitempty"`
	GatePassed bool                 `json:"gate_passed"`
	Approved   bool                 `json:"approved"`
}

// DimensionMove is one gate dimension whose status differs between the captured
// and candidate derivations.
type DimensionMove struct {
	ID     string `json:"id"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// AbsentDimension names a side that carries no such dimension.
const AbsentDimension = "absent"

// Moves lists every dimension whose status differs, captured order first,
// then candidate-only dimensions.
func (r *PolicyReplay) Moves() []DimensionMove {
	moves := make([]DimensionMove, 0, len(r.Captured.Dimensions))
	seen := make(map[string]bool, len(r.Captured.Dimensions))
	for _, dim := range r.Captured.Dimensions {
		seen[dim.ID] = true
		if move := r.moveOf(dim); move != nil {
			moves = append(moves, *move)
		}
	}
	for _, dim := range r.Candidate.Dimensions {
		if seen[dim.ID] {
			continue
		}
		moves = append(moves, DimensionMove{ID: dim.ID, Before: AbsentDimension, After: dim.Status})
	}
	return moves
}

func (r *PolicyReplay) moveOf(dim core.GateDimension) *DimensionMove {
	after, ok := dimensionStatus(r.Candidate.Dimensions, dim.ID)
	if !ok {
		after = AbsentDimension
	}
	if after == dim.Status {
		return nil
	}
	return &DimensionMove{ID: dim.ID, Before: dim.Status, After: after}
}

func dimensionStatus(dims []core.GateDimension, id string) (string, bool) {
	for _, dim := range dims {
		if dim.ID == id {
			return dim.Status, true
		}
	}
	return "", false
}

func gateFlagsNamed(f *Flags) bool {
	return f.Check != "" || f.Completeness || f.Coverage != "" || f.MaxRisk != "" || f.CompareSet
}

const replayGateRefusal = "a replay reports a comparison and exits 0: gate flags would have " +
	"their exit code swallowed and --compare would be ignored"

func validateReplayRequest(req *Request) *core.RefusalError {
	if req.Flags.Policy == "" {
		return replayRefusal("--policy needs a policy file to replay")
	}
	if gateFlagsNamed(&req.Flags) {
		return replayRefusal(replayGateRefusal)
	}
	return nil
}

// Replay derives the bundle's decision under its captured policy and under
// the candidate policy named by Flags.Policy.
func Replay(ctx context.Context, req *Request) (*PolicyReplay, *core.RefusalError) {
	if ref := validateReplayRequest(req); ref != nil {
		return nil, ref
	}
	flags := normalizeFlags(req)
	if ref := validateReportFlags(&flags); ref != nil {
		return nil, ref
	}
	st := &state{
		req:      req,
		flags:    flags,
		warnings: append([]string{}, req.Warnings...),
	}
	if ref := loadState(ctx, st); ref != nil {
		return nil, ref
	}
	if ref := loadRunPolicy(st); ref != nil {
		return nil, ref
	}
	if st.policy == nil || st.policy.Resolved == nil {
		return nil, replayRefusal("run bundle carries no typed policy to replay against — re-fetch or re-run the bundle")
	}
	st.specFailures = specFailuresWithExecution(st)
	candidate, candidateRoot, ref := resolveCandidatePolicy(req.Flags.Policy, st.policy.Resolved, st.policy.BaseSHA)
	if ref != nil {
		return nil, ref
	}
	return &PolicyReplay{
		Captured:  deriveDecision(st, st.policy.Resolved, &st.policy.Root),
		Candidate: deriveDecision(st, candidate, &candidateRoot),
	}, nil
}

func deriveDecision(st *state, resolved *config.Resolved, root *config.RequirementSet) Decision {
	derived := *st
	derived.warnings = nil
	req := *st.req
	req.Progress = nil
	derived.req = &req
	derived.compliance = nil
	derived.decisionCompliance = nil
	derived.requiredGaps = nil
	policy := *st.policy
	policy.Resolved = resolved
	policy.Root = *root
	policy.Outcomes = candidateOutcomes(st.policy.Resolved, resolved, st.policy.Outcomes)
	derived.policy = &policy
	evaluateCompliance(&derived)
	derived.approval = approval.Evaluate(derived.entries, st.flags.Check, st.flags.Category,
		derived.decisionCompliance, st.specFailures, candidateCoverage(st.evidenceInput(), resolved))
	failed, gate := gateTail(&derived)
	return Decision{
		Dimensions: gate.Dimensions,
		Reason:     derived.approval.Reason,
		GatePassed: !failed,
		Approved:   derived.approval.Approved,
	}
}

func resolveCandidatePolicy(
	path string, captured *config.Resolved, baseSHA string,
) (*config.Resolved, config.RequirementSet, *core.RefusalError) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, config.RequirementSet{}, replayRefusal("cannot read candidate policy " + path)
	}
	cfg, ref := config.ParseFile(path, raw)
	if ref != nil {
		return nil, config.RequirementSet{}, ref
	}
	resolved, ref := config.Resolve(&config.Inputs{
		Repo:  cfg,
		Files: capturedFiles(captured),
	})
	if ref != nil {
		return nil, config.RequirementSet{}, ref
	}
	resolved.Privacy = captured.Privacy
	return resolved, config.RootSet(cfg, baseSHA), nil
}

func capturedFiles(captured *config.Resolved) []config.FileInput {
	out := make([]config.FileInput, 0, len(captured.Files))
	for i := range captured.Files {
		out = append(out, config.FileInput{Path: captured.Files[i].Path, OldPath: captured.Files[i].OldPath})
	}
	return out
}

func candidateCoverage(ev approval.Evidence, resolved *config.Resolved) approval.Evidence {
	if ev.Receipt == nil || ev.Receipt.Spec.Total == 0 {
		return ev
	}
	minimum := evidence.DefaultSpecCoverageMin
	if captured := resolved.Defaults.Values.SpecCoverageMin; captured > 0 {
		minimum = captured
	}
	receipt := *ev.Receipt
	receipt.Spec.Min = minimum
	receipt.Spec.Met = evidence.MeetsSpecCoverage(receipt.Spec.Covered, receipt.Spec.Total, minimum)
	ev.Receipt = &receipt
	return ev
}

func candidateOutcomes(captured, candidate *config.Resolved, outcomes []config.CheckObservation) []config.CheckObservation {
	if captured == nil || candidate == nil || len(outcomes) == 0 {
		return outcomes
	}
	capturedSets := groupFileSets(captured)
	candidateIDs := groupIDs(candidate)
	out := make([]config.CheckObservation, len(outcomes))
	for i := range outcomes {
		out[i] = outcomes[i]
		out[i].Group = rekey(capturedSets, candidateIDs, outcomes[i].Group)
	}
	return out
}

func rekey(capturedSets, candidateIDs map[string]string, group string) string {
	key, ok := capturedSets[group]
	if !ok {
		return group
	}
	if id, ok := candidateIDs[key]; ok {
		return id
	}
	return group
}

func groupFileSets(resolved *config.Resolved) map[string]string {
	out := make(map[string]string, len(resolved.Plan.Groups))
	for i := range resolved.Plan.Groups {
		group := &resolved.Plan.Groups[i]
		out[group.ID] = groupFilesKey(group.Files)
	}
	return out
}

func groupIDs(resolved *config.Resolved) map[string]string {
	out := make(map[string]string, len(resolved.Plan.Groups))
	for i := range resolved.Plan.Groups {
		group := &resolved.Plan.Groups[i]
		out[groupFilesKey(group.Files)] = group.ID
	}
	return out
}

func groupFilesKey(files []string) string {
	sorted := slices.Clone(files)
	slices.Sort(sorted)
	var b strings.Builder
	for _, file := range sorted {
		b.WriteString(strconv.Itoa(len(file)))
		b.WriteByte(':')
		b.WriteString(file)
	}
	return b.String()
}

func replayRefusal(message string) *core.RefusalError {
	return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf("%s", message)}
}
