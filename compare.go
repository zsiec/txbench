package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
)

// The COMPARE ("bake-off") mode boots several implementations at once — each its
// own Prism + impaired leg on its own port — and drives every subject's relay
// from ONE shared toxic stack built with the SAME seed. So all subjects face the
// identical test simultaneously, and you watch side-by-side in the browser which
// transport defends the impairment and which breaks first, each with its own
// fate-strip timeline.

// cmpSubject is one booted player under comparison.
type cmpSubject struct {
	impl string
	sess *playerSession
	url  string
	ln   net.Listener
}

// handleCompareStart boots the selected subjects (?impls=a,b,c — 2..4) and
// returns their player URLs. Switching the subject set re-arms (tears down +
// reboots). Pollable: {starting} while warming, {subjects:[{impl,url}]} once up,
// {error} on failure.
func (c *cockpit) handleCompareStart(w http.ResponseWriter, r *http.Request) {
	impls := parseImpls(r.URL.Query().Get("impls"))
	if len(impls) < 2 {
		respondJSON(w, map[string]any{"error": "select at least 2 subjects to compare"})
		return
	}
	sig := strings.Join(impls, ",")
	c.cmpMu.Lock()
	switch {
	case len(c.cmpSubjects) > 0 && c.cmpSig == sig:
		subs := cmpSubjectList(c.cmpSubjects)
		c.cmpMu.Unlock()
		respondJSON(w, map[string]any{"subjects": subs})
		return
	case (len(c.cmpSubjects) > 0 || c.cmpErr != "") && c.cmpSig != sig:
		old := c.cmpSubjects
		c.cmpSubjects, c.cmpErr, c.cmpStarting, c.cmpSig = nil, "", true, sig
		c.cmpMu.Unlock()
		go func() {
			shutdownSubjects(old)
			c.bootCompare(impls)
		}()
		respondJSON(w, map[string]any{"starting": true})
		return
	case c.cmpErr != "":
		e := c.cmpErr
		c.cmpMu.Unlock()
		respondJSON(w, map[string]any{"error": e})
		return
	case c.cmpStarting:
		c.cmpMu.Unlock()
		respondJSON(w, map[string]any{"starting": true})
		return
	}
	c.cmpStarting, c.cmpSig = true, sig
	c.cmpMu.Unlock()
	go c.bootCompare(impls)
	respondJSON(w, map[string]any{"starting": true})
}

// bootCompare boots each subject sequentially (one Prism + impaired leg each),
// then applies the current shared toxic stack to all of them.
func (c *cockpit) bootCompare(impls []string) {
	fail := func(msg string) {
		c.cmpMu.Lock()
		c.cmpErr = msg
		c.cmpStarting = false
		c.cmpMu.Unlock()
	}
	subjects := make([]*cmpSubject, 0, len(impls))
	for _, impl := range impls {
		sess, err := preparePlayerSession(impl, defaultParams(impl))
		if err != nil {
			shutdownSubjects(subjects)
			fail(fmt.Sprintf("%s: %v", impl, err))
			return
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			sess.shutdown()
			shutdownSubjects(subjects)
			fail(err.Error())
			return
		}
		go func() { _ = http.Serve(ln, withCOI(playerMux(sess))) }()
		subjects = append(subjects, &cmpSubject{
			impl: impl, sess: sess, ln: ln,
			url: "http://" + ln.Addr().String() + "/?stream=demo&embed=1&compare=1",
		})
	}
	c.cmpMu.Lock()
	c.cmpSubjects = subjects
	c.cmpStarting = false
	c.cmpRebuildLocked() // apply any existing shared test to the fresh subjects
	c.cmpMu.Unlock()
}

// handleCompareToxics is the shared test's control plane: GET lists it, POST adds
// a toxic and fans it out to every subject's relay.
func (c *cockpit) handleCompareToxics(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		c.cmpMu.Lock()
		out := append([]toxic{}, c.cmpToxics...)
		c.cmpMu.Unlock()
		respondJSON(w, out)
	case http.MethodPost:
		var body struct {
			Kind   string             `json:"kind"`
			Params map[string]float64 `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		def := defaultToxic(body.Kind)
		if def == nil {
			http.Error(w, "unknown toxic kind", http.StatusBadRequest)
			return
		}
		for k, v := range body.Params {
			def[k] = v
		}
		c.cmpMu.Lock()
		c.cmpNextID++
		t := toxic{ID: fmt.Sprintf("c%d", c.cmpNextID), Kind: body.Kind, Params: def}
		c.cmpToxics = append(c.cmpToxics, t)
		c.cmpRebuildLocked()
		c.cmpMu.Unlock()
		respondJSON(w, t)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleCompareToxic patches or deletes one shared toxic and re-fans the test.
func (c *cockpit) handleCompareToxic(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/compare/toxics/")
	switch r.Method {
	case http.MethodPatch:
		var params map[string]float64
		if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		c.cmpMu.Lock()
		idx := cmpIndexOf(c.cmpToxics, id)
		if idx < 0 {
			c.cmpMu.Unlock()
			http.NotFound(w, r)
			return
		}
		for k, v := range params {
			c.cmpToxics[idx].Params[k] = v
		}
		c.cmpRebuildLocked()
		t := c.cmpToxics[idx]
		c.cmpMu.Unlock()
		respondJSON(w, t)
	case http.MethodDelete:
		c.cmpMu.Lock()
		if idx := cmpIndexOf(c.cmpToxics, id); idx >= 0 {
			c.cmpToxics = append(c.cmpToxics[:idx], c.cmpToxics[idx+1:]...)
			c.cmpRebuildLocked()
		}
		c.cmpMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// cmpRebuildLocked fans the shared toxic stack out to every subject's relay so
// they all impair the identical test (same stack, same seed). Caller holds cmpMu.
func (c *cockpit) cmpRebuildLocked() {
	for _, s := range c.cmpSubjects {
		s.sess.mu.Lock()
		s.sess.toxics = append([]toxic{}, c.cmpToxics...)
		_ = s.sess.rebuildLocked()
		s.sess.mu.Unlock()
	}
}

func (c *cockpit) shutdownCompare() {
	c.cmpMu.Lock()
	subs := c.cmpSubjects
	c.cmpSubjects, c.cmpSig, c.cmpErr = nil, "", ""
	c.cmpMu.Unlock()
	shutdownSubjects(subs)
}

func cmpSubjectList(subs []*cmpSubject) []map[string]string {
	out := make([]map[string]string, 0, len(subs))
	for _, s := range subs {
		out = append(out, map[string]string{"impl": s.impl, "url": s.url})
	}
	return out
}

func shutdownSubjects(subs []*cmpSubject) {
	for _, s := range subs {
		if s == nil {
			continue
		}
		if s.sess != nil {
			s.sess.shutdown()
		}
		if s.ln != nil {
			_ = s.ln.Close()
		}
	}
}

func cmpIndexOf(toxics []toxic, id string) int {
	for i := range toxics {
		if toxics[i].ID == id {
			return i
		}
	}
	return -1
}

// parseImpls parses a comma-separated impl list into a deduped, validated slice
// capped at 4 subjects (keeping the grid + resource cost sane).
func parseImpls(s string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 4)
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] || !validImpl(p) {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) == 4 {
			break
		}
	}
	return out
}
