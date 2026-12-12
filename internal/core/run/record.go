package run

import (
	"os"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/recipe"
	"github.com/stainless-code/verdict/internal/envsecret"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	launcherFile      = "launcher.json"
	runOutputFile     = ".run.out"
	runOutputFileMode = 0o600
	roundsDir         = ".run.rounds"
	roundsDirMode     = 0o700
	roundEvidenceMode = 0o600
)

const (
	launcherSchema = "1"
	tailCap        = 4000
)

type launcherRepair struct {
	Rounds        int  `json:"rounds"`
	RoundsToValid int  `json:"rounds_to_valid"`
	FinalValid    bool `json:"final_valid"`
}

type launcherProbe struct {
	Args []string `json:"args"`
	OK   bool     `json:"ok"`
}

type launcher struct { //nolint:govet // field order is the published property order
	SchemaVersion string             `json:"schema_version"`
	Agent         string             `json:"agent"`
	AgentSource   string             `json:"agent_source,omitempty"`
	Binary        string             `json:"binary"`
	Argv          []string           `json:"argv"`
	Bundle        string             `json:"bundle"`
	Artifact      string             `json:"artifact"`
	Recipe        *recipe.Plan       `json:"recipe,omitempty"`
	StartedAt     string             `json:"started_at"`
	Timeout       int                `json:"timeout"`
	DurationMS    *int               `json:"duration_ms,omitempty"`
	Probe         *launcherProbe     `json:"probe,omitempty"`
	EndedAt       string             `json:"ended_at,omitempty"`
	Exit          *int               `json:"exit,omitempty"`
	TimedOut      *bool              `json:"timed_out,omitempty"`
	ArtifactFresh *bool              `json:"artifact_fresh,omitempty"`
	ArtifactBytes *int64             `json:"artifact_bytes,omitempty"`
	Salvaged      bool               `json:"salvaged,omitempty"`
	OutputTail    string             `json:"output_tail,omitempty"`
	Repair        *launcherRepair    `json:"repair,omitempty"`
	Attempts      []core.RunAttempt  `json:"attempts,omitempty"`
	Budget        *core.ReviewBudget `json:"budget,omitempty"`
}

func (r *launcher) path(dir string) string { return dir + "/" + launcherFile }

func writeLauncher(path string, rec *launcher) (time.Time, *core.RefusalError) {
	data := []byte(jq.PrettyOrdered(core.Wire(rec)))
	if err := atomic.WriteFile(path, data); err != nil {
		return time.Time{}, &core.RefusalError{
			Code:    codeRecordFailed,
			Message: core.Msgf("could not write the launcher record %s: %v", path, err),
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, &core.RefusalError{
			Code:    codeRecordFailed,
			Message: core.Msgf("could not stat the launcher record %s: %v", path, err),
		}
	}
	return info.ModTime(), nil
}

func writeRunOutput(path, output string) error {
	if err := atomic.WriteFileMode(path, []byte(output), runOutputFileMode); err != nil {
		return jq.Sealed("write run output "+path, err)
	}
	return nil
}

func tailOf(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func scrubSecrets(text string, environ, argSecrets []string) string {
	values := secretValues(environ)
	values = append(values, argSecrets...)
	return envsecret.ScrubValues(text, values)
}
