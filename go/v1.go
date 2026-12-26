package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
)

// v1 is the API of api/v1.yaml, under /api/v1. It answers on the HTTPS port only, and the old
// routes on the plain one only. It has its own credential (a device token in Authorization: Bearer,
// never a cookie or a query value) and its own answers: 2xx means it is as asked, anything else
// is a Problem with a detail.
// This file owns the router, the token check and the helpers every handler shares; the
// handlers are in v1_status.go, v1_launcher.go (launch, stop, projects, settings), v1_roots.go,
// v1_files.go (folder, file), v1_upload.go and pairing.go.

const v1Prefix = "/api/v1"

const maxJSONBody = 64 << 10

func isV1(path string) bool { return path == v1Prefix || strings.HasPrefix(path, v1Prefix+"/") }

type v1Handler func(s *Server, w http.ResponseWriter, r *http.Request, q url.Values)

// v1Routes maps "METHOD /path" to its handler. A path that exists with another method is 405.
var v1Routes = map[string]v1Handler{
	"GET /status":     (*Server).v1Status,
	"POST /launch":    (*Server).v1Launch,
	"POST /stop":      (*Server).v1Stop,
	"POST /projects":  (*Server).v1CreateProject,
	"PUT /settings":   (*Server).v1PutSettings,
	"GET /roots":      (*Server).v1Roots,
	"POST /roots":     (*Server).v1AddRoot,
	"DELETE /roots":   (*Server).v1RemoveRoot,
	"GET /folder":     (*Server).v1Folder,
	"GET /file":       (*Server).v1Download,
	"DELETE /file":    (*Server).v1Delete,
	"GET /upload":     (*Server).v1GetUpload,
	"PUT /upload":     (*Server).v1PutUpload,
	"GET /pairing":    (*Server).v1Challenge,
	"POST /pairing":   (*Server).v1Pair,
	"DELETE /pairing": (*Server).v1Unpair,
}

func (s *Server) serveV1(w http.ResponseWriter, r *http.Request) {
	// A body that was not read leaves the connection unusable, so a refusal closes it.
	hasBody := r.Method == http.MethodPut || r.Method == http.MethodPost
	if r.TLS == nil { // before the token check, so plain HTTP never says whether a token is good
		s.problem(w, r, http.StatusForbidden, "this API is served over HTTPS only", hasBody)
		return
	}
	if tok := bearer(r); !s.deviceFor(tok) && !s.mayPair(r, tok) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		s.problem(w, r, http.StatusUnauthorized, "no valid device token", hasBody)
		return
	}
	if r.Method == http.MethodHead || r.Method == http.MethodOptions {
		w.Header().Set("Allow", "GET, POST, PUT, DELETE")
		s.problem(w, r, http.StatusMethodNotAllowed, "method not allowed", hasBody)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, v1Prefix)
	h, ok := v1Routes[r.Method+" "+path]
	if !ok {
		for _, m := range []string{"GET", "POST", "PUT", "DELETE"} {
			if _, there := v1Routes[m+" "+path]; there {
				s.problem(w, r, http.StatusMethodNotAllowed, "method not allowed", hasBody)
				return
			}
		}
		s.send(w, r, http.StatusNotFound, []byte("not found"), sendOpts{ctype: "text/plain; charset=utf-8", closeConn: hasBody})
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery) // r.URL.Query() would drop a pair that does not parse
	if err != nil {
		s.problem(w, r, http.StatusBadRequest, "the query string does not parse", hasBody)
		return
	}
	h(s, w, r, q)
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// problem answers a failure: application/problem+json with the one member a client needs.
func (s *Server) problem(w http.ResponseWriter, r *http.Request, code int, detail string, closeConn bool) {
	b, _ := json.Marshal(map[string]string{"detail": detail})
	s.send(w, r, code, b, sendOpts{ctype: "application/problem+json", closeConn: closeConn})
}

// v1JSON answers 2xx with a JSON body.
func (s *Server) v1JSON(w http.ResponseWriter, code int, v any) { s.jsonOut(w, code, v) }

// v1NoContent answers 204.
func (s *Server) v1NoContent(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusNoContent)
}

// decodeBody reads a JSON object of at most 64 KiB into dst and refuses a member dst does not
// have, trailing data, or a body that is not an object. On failure it has answered 400.
func (s *Server) decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
	if err != nil || len(b) > maxJSONBody {
		s.problem(w, r, 400, "the body is unreadable or over 64 KiB", true)
		return false
	}
	if !exactMembers(b, dst) {
		s.problem(w, r, 400, "the body is not a JSON object of the documented shape", false)
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || dec.Decode(&json.RawMessage{}) != io.EOF {
		s.problem(w, r, 400, "the body is not a JSON object of the documented shape", false)
		return false
	}
	return true
}

// onlyQuery is true when q holds no name outside allowed. Otherwise it has answered 400.
func (s *Server) onlyQuery(w http.ResponseWriter, r *http.Request, q url.Values, allowed ...string) bool {
	for k := range q {
		known := false
		for _, a := range allowed {
			known = known || a == k
		}
		if !known {
			s.problem(w, r, 400, "unknown parameter "+strconv.Quote(k), r.Method == http.MethodPut)
			return false
		}
	}
	return true
}

// exactMembers is true when b is one JSON object whose member names are each exactly a json
// name of dst's struct, once. encoding/json alone would take "Project" for "project" and the
// last of two equal names.
func exactMembers(b []byte, dst any) bool {
	t := reflect.TypeOf(dst)
	if t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct {
		return false
	}
	known := map[string]bool{}
	for i := 0; i < t.Elem().NumField(); i++ {
		if name, _, _ := strings.Cut(t.Elem().Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			known[name] = true
		}
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		k, err := dec.Token()
		name, isStr := k.(string)
		if err != nil || !isStr || !known[name] || seen[name] {
			return false
		}
		seen[name] = true
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return false
		}
	}
	return true
}
