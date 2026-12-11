package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/stainless-code/verdict/internal/core"
	learncore "github.com/stainless-code/verdict/internal/core/learn"
	"github.com/stainless-code/verdict/internal/core/query"
	triagecore "github.com/stainless-code/verdict/internal/core/triage"
)

const (
	csrfHeader     = "X-Verdict-CSRF"
	csrfBodyCap    = 64 * 1024
	kbDefaultRigor = "pointed"
	badBodyReason  = "bad-body"
	badBodyMessage = "writes accept one bounded JSON object"
)

type triageBody struct {
	Root      string `json:"root"`
	Bundle    string `json:"bundle"`
	Sig       string `json:"sig"`
	Status    string `json:"status"`
	Rationale string `json:"rationale,omitempty"`
	Force     bool   `json:"force,omitempty"`
}

type kbPromoteBody struct {
	Root       string `json:"root"`
	Rule       string `json:"rule"`
	Scope      string `json:"scope,omitempty"`
	Rigor      string `json:"rigor,omitempty"`
	Provenance string `json:"provenance,omitempty"`
	ID         string `json:"id,omitempty"`
}

func (s *Server) guardWrite(next http.HandlerFunc) http.Handler {
	return s.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.csrfAllowed(r) {
			s.problem(w, http.StatusForbidden, "bad-csrf",
				"writes require the per-session X-Verdict-CSRF token")
			return
		}
		if origin := r.Header.Get("Origin"); origin == "" || !s.originAllowed(origin) {
			s.problem(w, http.StatusForbidden, "bad-origin",
				"cross-origin requests are refused")
			return
		}
		if !hasJSONContentType(r) {
			s.problem(w, http.StatusBadRequest, "bad-content-type",
				"writes accept application/json only")
			return
		}
		next(w, r)
	}))
}

func (s *Server) csrfAllowed(r *http.Request) bool {
	candidate := r.Header.Get(csrfHeader)
	return candidate != "" && s.csrf != "" && equalSecret(candidate, s.csrf)
}

func hasJSONContentType(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && media == "application/json"
}

func decodeJSON[T any](w http.ResponseWriter, r *http.Request, s *Server, out *T) bool {
	r.Body = http.MaxBytesReader(w, r.Body, csrfBodyCap)
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		s.problem(w, http.StatusBadRequest, badBodyReason,
			badBodyMessage)
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		s.problem(w, http.StatusBadRequest, badBodyReason,
			badBodyMessage)
		return false
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(out); err != nil {
		s.problem(w, http.StatusBadRequest, badBodyReason,
			badBodyMessage)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		s.problem(w, http.StatusBadRequest, badBodyReason,
			badBodyMessage)
		return false
	}
	return true
}

func (s *Server) handleTriage(w http.ResponseWriter, r *http.Request) {
	var body triageBody
	if !decodeJSON(w, r, s, &body) {
		return
	}
	if !query.ValidSig(body.Sig) {
		s.problem(w, http.StatusBadRequest, "bad-sig",
			"triage requires a valid finding sig")
		return
	}
	rootPath, _, ok := s.resolveWrite(w, body.Root, body.Bundle)
	if !ok {
		return
	}
	resp, ref := triagecore.Run(r.Context(), &triagecore.Request{
		Runtime:        s.writeRuntime(),
		Pr:             body.Bundle,
		RepoRoot:       rootPath,
		Sig:            body.Sig,
		Status:         body.Status,
		Rationale:      body.Rationale,
		Force:          body.Force,
		RefuseWithheld: true,
	})
	if ref != nil {
		if ref.Code == "unknown-sig" {
			s.problem(w, http.StatusNotFound, "not-found", "no such finding")
			return
		}
		s.writeRefusal(w, verbServe, body.Bundle, ref)
		return
	}
	s.layer.Invalidate()
	s.writeEnvelope(w, core.RenderEnvelope(verbServe, "", body.Bundle, resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire(), nil))
}

func (s *Server) handleKBPromote(w http.ResponseWriter, r *http.Request) {
	var body kbPromoteBody
	if !decodeJSON(w, r, s, &body) {
		return
	}
	rootPath, ok := s.resolveRootOnly(w, body.Root)
	if !ok {
		return
	}
	if body.Rigor == "" {
		body.Rigor = kbDefaultRigor
	}
	resp, ref := learncore.Run(r.Context(), &learncore.Request{
		Runtime:    s.writeRuntime(),
		RepoRoot:   rootPath,
		Rule:       body.Rule,
		Scope:      body.Scope,
		Rigor:      body.Rigor,
		Provenance: body.Provenance,
		ID:         body.ID,
	})
	if ref != nil {
		s.writeRefusal(w, verbServe, "", ref)
		return
	}
	s.layer.Invalidate()
	s.writeEnvelope(w, core.RenderEnvelope(verbServe, "", "", resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire(), nil))
}

func (s *Server) writeRuntime() *core.Runtime {
	return &core.Runtime{Now: s.now}
}

func (s *Server) resolveWrite(w http.ResponseWriter, rootID, bundle string) (string, string, bool) {
	rootPath, dir, err := s.layer.ResolveBundle(rootID, bundle)
	if errors.Is(err, query.ErrNotFound) {
		s.problem(w, http.StatusNotFound, "not-found", "no such root or bundle")
		return "", "", false
	}
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		s.writeRefusal(w, verbServe, bundle, ref)
		return "", "", false
	}
	if err != nil || rootPath == "" {
		s.problem(w, http.StatusInternalServerError, "internal", "bundle resolution failed")
		return "", "", false
	}
	return rootPath, dir, true
}

func (s *Server) resolveRootOnly(w http.ResponseWriter, rootID string) (string, bool) {
	rootPath, ok := s.layer.RootByID(rootID)
	if !ok {
		s.problem(w, http.StatusNotFound, "not-found", "no such root")
		return "", false
	}
	return rootPath, true
}
