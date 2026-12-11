package config

// ReadCompliance is the read-only compliance evaluation of one captured run:
// the blocking findings, the required checks still pending for the saved head,
// and whether the capture carries verified provenance. A read never appends an
// outcome and never executes a validation command.
type ReadCompliance struct {
	Blockers   []BlockingFinding
	Conflicts  []PrivacyConflict
	Pending    []CheckObservation
	HasPolicy  bool
	Unverified bool
}

// EvaluateReadCompliance evaluates the captured full finding set against the
// captured requirements. head is the reviewed head saved with the bundle:
// check standing is tied to that saved identity, so an observation from
// another head stays pending. Findings must be the unfiltered stored set, not
// a display-filtered view.
func EvaluateReadCompliance(rs *RunState, head string, findings []FindingView) ReadCompliance {
	if rs == nil || rs.Resolved == nil {
		return ReadCompliance{}
	}
	out := ReadCompliance{HasPolicy: hasCapturedPolicy(rs)}
	out.Blockers = CheckCompliance(rs.Resolved, rs.Root.Clauses, findings)
	out.Conflicts = PrivacyConflicts(rs)
	scopes := CheckScopes(rs.Resolved.Plan, &rs.Root)
	out.Pending = pendingUnknown(scopes, rs, head)
	return out
}

func hasCapturedPolicy(rs *RunState) bool {
	if setHasPolicy(&rs.Root) {
		return true
	}
	for i := range rs.Resolved.Files {
		if setHasPolicy(&rs.Resolved.Files[i].Requirements) {
			return true
		}
	}
	for i := range rs.Resolved.Plan.Groups {
		if groupHasPolicy(&rs.Resolved.Plan.Groups[i]) {
			return true
		}
	}
	return false
}

func groupHasPolicy(group *PlanGroup) bool {
	return len(group.Checks) > 0 || group.Depth == depthDeep || group.MaxLenses != nil
}

func setHasPolicy(set *RequirementSet) bool {
	return len(set.Clauses) > 0 || len(set.Checks) > 0
}

func pendingUnknown(scopes []CheckScope, rs *RunState, head string) []CheckObservation {
	pending := PendingChecks(scopes, rs.Outcomes, head)
	out := make([]CheckObservation, 0, len(pending))
	for i := range pending {
		if pending[i].Check == CheckNoOpenAboveBlock {
			continue
		}
		out = append(out, pending[i])
	}
	return out
}

// Satisfied reports whether the captured policy is fully satisfied: a policy
// exists, provenance verified, no blocking finding, and no pending check.
// Unknown or pending work never reads as satisfied.
func (c *ReadCompliance) Satisfied() bool {
	return c.HasPolicy && !c.Unverified && len(c.Blockers) == 0 &&
		len(c.Conflicts) == 0 && len(c.Pending) == 0
}
