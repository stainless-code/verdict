package serve

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const contentTypeJSON = "application/json; charset=utf-8"

const cspPolicy = cspDirectives + "frame-ancestors 'none'"

// embedCSPPolicy is cspPolicy under --embed-vscode. A webview page sits inside
// the editor window, so both of the editor's schemes are ancestors.
const embedCSPPolicy = cspDirectives + "frame-ancestors vscode-webview: vscode-file:"

const cspDirectives = "default-src 'self'; script-src 'self'; style-src 'self'; " +
	"img-src 'self' data:; connect-src 'self'; base-uri 'none'; " +
	"form-action 'none'; "

type securityHeader struct {
	name  string
	value string
}

var securityHeaders = []securityHeader{
	{name: "Content-Security-Policy", value: cspPolicy},
	{name: "Referrer-Policy", value: "no-referrer"},
	{name: "X-Content-Type-Options", value: "nosniff"},
	{name: "Cross-Origin-Resource-Policy", value: "same-origin"},
	{name: "Cross-Origin-Opener-Policy", value: "same-origin"},
	{name: "Permissions-Policy", value: "camera=(), microphone=(), geolocation=()"},
	{name: "Cache-Control", value: "no-store"},
}

type problemBody struct { //nolint:govet // three-field transport body; grouping beats padding
	Status  int    `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		if s.cfg.EmbedVSCode {
			w.Header().Set("Content-Security-Policy", embedCSPPolicy)
		}
		if s.rejected(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func setSecurityHeaders(w http.ResponseWriter) {
	for _, header := range securityHeaders {
		w.Header().Set(header.name, header.value)
	}
}

func (s *Server) rejected(w http.ResponseWriter, r *http.Request) bool {
	if badPath(r.URL.Path) {
		s.problem(w, http.StatusNotFound, "not-found", "no such route")
		return true
	}
	if !s.hostAllowed(r.Host) {
		s.problem(w, http.StatusForbidden, "bad-host", "host "+r.Host+" is not the listen address")
		return true
	}
	if !s.originAllowed(r.Header.Get("Origin")) {
		s.problem(w, http.StatusForbidden, "bad-origin", "cross-origin requests are refused")
		return true
	}
	return false
}

func badPath(p string) bool {
	if strings.Contains(p, `\`) {
		return true
	}
	for segment := range strings.SplitSeq(p, "/") {
		if segment == ".." {
			return true
		}
	}
	return strings.ContainsFunc(p, core.IsLineBreak)
}

func (s *Server) problem(w http.ResponseWriter, status int, reason, message string) {
	body, err := jq.Marshal(problemBody{Status: status, Reason: reason, Message: message})
	if err != nil {
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	fmt.Fprint(w, string(body))
}
