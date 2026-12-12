package core

import (
	"io/fs"
	"time"
)

// Progress observes human-facing lines emitted by a service.
type Progress interface {
	// Human receives rendered human output lines.
	Human(line string)
	// Warn receives one warning message.
	Warn(msg string)
	// Diag receives a raw diagnostic line that is neither human output nor a
	// warning.
	Diag(line string)
}

// Runtime is the injected per-invocation state every service receives.
type Runtime struct {
	PackFS    fs.FS
	Env       map[string]string
	Now       func() time.Time
	Progress  Progress
	Commander Commander
}

// TimeUTC formats the injected clock as UTC to the second.
func (r Runtime) TimeUTC() string {
	return NowUTC(r.now())
}

func (r Runtime) now() time.Time {
	if r.Now == nil {
		return time.Now()
	}
	return r.Now()
}

// ReviewModel reads the REVIEW_MODEL knob.
func (r Runtime) ReviewModel() string { return r.Env["REVIEW_MODEL"] }

// Human forwards a human line to the observer when one is installed.
func (r Runtime) Human(line string) {
	if r.Progress != nil {
		r.Progress.Human(line)
	}
}

// Warn forwards a warning to the observer when one is installed.
func (r Runtime) Warn(msg string) {
	if r.Progress != nil {
		r.Progress.Warn(msg)
	}
}

// Diag forwards a raw diagnostic line to the observer when one is installed.
func (r Runtime) Diag(line string) {
	if r.Progress != nil {
		r.Progress.Diag(line)
	}
}

// ReadRequest is the invocation shared by the read verbs.
type ReadRequest struct {
	*Runtime
	Repo     string
	Pr       string
	Forces   *GlobalForces
	Root     *string
	RepoRoot string
}

// ForcesOrEmpty returns the global forces, or an empty set when unset.
func (q ReadRequest) ForcesOrEmpty() *GlobalForces {
	if q.Forces == nil {
		return &GlobalForces{}
	}
	return q.Forces
}

// ReviewModel reads the REVIEW_MODEL knob.
func (q ReadRequest) ReviewModel() string {
	if q.Runtime == nil {
		return ""
	}
	return q.Runtime.ReviewModel()
}

// RootPath returns the checkout root ("" when unset).
func (q ReadRequest) RootPath() string {
	if q.Root == nil {
		return ""
	}
	return *q.Root
}

// RepoRootPath returns the reviewed repository root ("." when unset).
func (q ReadRequest) RepoRootPath() string {
	if q.RepoRoot == "" {
		return "."
	}
	return q.RepoRoot
}

// BundleTarget returns the invocation's (repo, pr, repoRoot) triple.
func (q ReadRequest) BundleTarget() (repo, pr, repoRoot string) {
	return q.Repo, q.Pr, q.RepoRoot
}

// TimeUTC formats the injected clock (zero time when no runtime is set).
func (q ReadRequest) TimeUTC() string {
	if q.Runtime == nil {
		return NowUTC(time.Time{})
	}
	return q.Runtime.TimeUTC()
}

// Warn forwards a warning when a runtime is installed.
func (q ReadRequest) Warn(msg string) {
	if q.Runtime != nil {
		q.Runtime.Warn(msg)
	}
}

// Diag forwards a diagnostic line when a runtime is installed.
func (q ReadRequest) Diag(line string) {
	if q.Runtime != nil {
		q.Runtime.Diag(line)
	}
}

// NowUTC formats t as UTC to the second.
func NowUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}
