package run

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
)

// mcpOff are the arguments that turn off every MCP server of the operator's own
// settings: one of them can reach the web, or run a command, for a model that
// verdict left no such tool.
func (st *state) mcpOff(def *agentcatalog.Launch) ([]string, *core.RefusalError) {
	if def.MCPOff.Flag == "" || st.req.AllowShell {
		return nil, nil
	}
	home := homeIn(st.childEnv())
	if home == "" {
		return nil, nil
	}
	path := filepath.Join(home, filepath.FromSlash(def.MCPOff.File))
	names, err := serverNames(path)
	if err != nil {
		return nil, st.refuseTooling(def, core.Msgf("may start the MCP servers in %s, which cannot be turned off (%v)", path, err))
	}
	if len(names) == 0 {
		return nil, nil
	}
	off := map[string]any{}
	for name := range names {
		off[name] = map[string]any{"disable": true}
	}
	value, err := jq.Marshal(map[string]any{keyMCPServers: off})
	if err != nil {
		return nil, st.refuseTooling(def, core.Msgf("may start MCP servers that cannot be turned off (%v)", err))
	}
	return []string{def.MCPOff.Flag + "=" + string(value)}, nil
}

func homeIn(env []string) string {
	if runtime.GOOS == goosWindows {
		return envValue(env, "USERPROFILE", true)
	}
	return envValue(env, "HOME", false)
}

const keyMCPServers = "mcpServers"

func serverNames(path string) (map[string]json.RawMessage, error) {
	raw, err := noblock.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // no settings, no servers
	}
	if err != nil {
		return nil, jq.Sealed("read it", err)
	}
	var settings struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, jq.Sealed("parse it", err)
	}
	return settings.Servers, nil
}
