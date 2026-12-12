package hostsandbox

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

func credentialTable(reviewer string) ([]string, []credentialVar) {
	rows := agentcatalog.All()
	own := ownDeclaration(rows, reviewer)
	paths := append([]string(nil), CredentialPaths...)
	var declared []credentialVar
	for i := range rows {
		if logins := rows[i].Logins; logins != nil {
			paths = append(paths, hiddenPaths(logins.Files, own.Files)...)
			declared = append(declared, movedLogins(logins)...)
		}
	}
	kept := movedLogins(own)
	declared = slices.DeleteFunc(declared, func(v credentialVar) bool { return slices.Contains(kept, v) })
	return paths, append(append([]credentialVar(nil), credentialEnv...), declared...)
}

func hiddenPaths(files, own []string) []string {
	out := make([]string, 0, len(files))
	for _, file := range files {
		if !slices.Contains(own, file) {
			out = append(out, filepath.FromSlash(file))
		}
	}
	return out
}

func ownDeclaration(rows []agentcatalog.Agent, reviewer string) *agentcatalog.Logins {
	for i := range rows {
		row := &rows[i]
		if row.Name == reviewer && row.Logins != nil && row.Launch != nil && len(row.Launch.StateEphemeral) == 0 {
			return row.Logins
		}
	}
	return new(agentcatalog.Logins)
}

func movedLogins(logins *agentcatalog.Logins) []credentialVar {
	var out []credentialVar
	for _, moved := range logins.Moved {
		if moved.Database {
			out = append(out, credentialVar{name: moved.Name, database: true})
			continue
		}
		out = append(out, movedFiles(logins.Files, moved)...)
	}
	return out
}

func movedFiles(files []string, moved agentcatalog.LoginVar) []credentialVar {
	var out []credentialVar
	for _, file := range files {
		if rest, ok := belowRoot(file, moved.Root); ok {
			suffix := filepath.Join(filepath.FromSlash(moved.To), filepath.FromSlash(rest))
			out = append(out, credentialVar{name: moved.Name, suffix: suffix})
		}
	}
	return out
}

func belowRoot(file, root string) (string, bool) {
	switch root {
	case "":
		return file, true
	case file:
		return "", true
	}
	return strings.CutPrefix(file, root+"/")
}

// RelocationVars names every variable that moves a credential or login
// store: the relocation half of the table and every catalog row's
// [agentcatalog.LoginVar]. A relative value resolves against the directory a
// tool runs in, which can be the checkout under review, so a child must never
// be handed one.
func RelocationVars() []string {
	_, vars := credentialTable("")
	names := make([]string, 0, len(vars))
	for _, v := range vars {
		names = append(names, v.name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}
