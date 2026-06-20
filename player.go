package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	irelay "github.com/zsiec/impair/relay"
	iscn "github.com/zsiec/impair/scenario"
)

// runPlayer is the embedded-player demo (P4.4): Prism's real WebCodecs browser
// player, but with the decoded picture flowing through the deterministic impair
// relay. We run Prism's WebTransport server + SRT push of the bundled stream,
// put a swappable-engine relay in front of the WebTransport QUIC/UDP port, and
// serve Prism's player with the cert-hash rewritten so the browser connects
// THROUGH the relay — plus an injected impairment overlay (the same toxic
// sliders as -moqlive). Drag downlink loss up and watch the actual rendered
// frames freeze, tear, and fall behind the audio in the browser.
//
// The media pipeline (Prism MoQ over QUIC through the seeded relay) is the same
// one the headless matrix + -moqlive console exercise and verify; this adds the
// browser's WebCodecs rendering on top, which must be viewed in a real browser
// (WebTransport is a secure-context API — use the printed http://127.0.0.1 URL).
func runPlayer(addr string) error {
	sess, err := preparePlayerSession()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); sess.shutdown(); os.Exit(0) }()

	fmt.Printf("Embedded player (Prism WebCodecs through the impair relay):\n")
	fmt.Printf("  open  http://127.0.0.1%s/?stream=demo   in a WebTransport browser (Chrome/Edge)\n", portOnly(addr))
	fmt.Printf("  (127.0.0.1 is a secure context, so WebTransport works without TLS on this control plane)\n")
	return http.ListenAndServe(addr, withCOI(playerMux(sess)))
}

// preparePlayerSession resolves Prism, builds its binaries, and starts the live
// pipeline (Prism WebTransport + SRT push of the looped clip + a clean relay in
// front of the WebTransport port). Shared by -player and the console's LIVE mode.
func preparePlayerSession() (*playerSession, error) {
	prismDir := prismRoot()
	ts := filepath.Join(prismDir, "test", "harness", "BigBuckBunny_256x144-24fps.ts")
	webDir := filepath.Join(prismDir, "web", "dist")
	if !isFile(ts) {
		return nil, fmt.Errorf("Prism stream not found at %s; set $PRISM_DIR", ts)
	}
	if !isFile(filepath.Join(webDir, "index.html")) {
		return nil, fmt.Errorf("Prism web player not built at %s — run `make web-build` in %s", webDir, prismDir)
	}
	prismBin, err := goBuild(prismDir, "prism", "./cmd/prism")
	if err != nil {
		return nil, err
	}
	pushBin, err := goBuild(prismDir, "srt-push", "./test/tools/srt-push")
	if err != nil {
		return nil, err
	}
	return startPlayer(prismBin, pushBin, ts, webDir)
}

// playerMux wires the player session's routes: the cert-hash rewrite (browser ->
// relay), the Prism API proxy, the toxic-stack control plane, and the injected
// player page.
func playerMux(sess *playerSession) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/cert-hash", sess.handleCertHash) // rewrite addr -> relay port
	mux.HandleFunc("/api/", sess.proxyAPI)                // other /api/* -> Prism
	mux.HandleFunc("/impair/toxics", sess.handleToxics)
	mux.HandleFunc("/impair/toxics/", sess.handleToxic)
	mux.HandleFunc("/impair/stats", sess.handleStats)
	mux.HandleFunc("/", sess.serveWeb) // injected player + static assets
	return mux
}

type playerSession struct {
	relay     *irelay.Relay
	relayPort int
	prismAPI  *url.URL // Prism's HTTPS API base
	webDir    string
	prism     *exec.Cmd
	push      *exec.Cmd

	mu     sync.Mutex
	toxics []toxic
	nextID int
}

func startPlayer(prismBin, pushBin, ts, webDir string) (*playerSession, error) {
	wtPort, err := freeUDPPort()
	if err != nil {
		return nil, err
	}
	apiPort, err := freeTCPPort()
	if err != nil {
		return nil, err
	}
	srtPort, err := freeUDPPort()
	if err != nil {
		return nil, err
	}
	prism := exec.Command(prismBin)
	prism.Env = append(os.Environ(),
		fmt.Sprintf("WT_ADDR=127.0.0.1:%d", wtPort),
		fmt.Sprintf("API_ADDR=127.0.0.1:%d", apiPort),
		fmt.Sprintf("SRT_ADDR=127.0.0.1:%d", srtPort),
		"WEB_DIR="+webDir,
	)
	plog, _ := os.Create(filepath.Join(os.TempDir(), "tw-player-prism.log"))
	if plog != nil {
		prism.Stdout, prism.Stderr = plog, plog
	}
	if err := prism.Start(); err != nil {
		return nil, fmt.Errorf("prism start: %w", err)
	}
	if !waitUDPBound(wtPort, 10*time.Second) {
		killProc(prism)
		return nil, fmt.Errorf("prism WebTransport never bound :%d", wtPort)
	}
	time.Sleep(1 * time.Second)

	// Push the bundled stream (the tool loops it for a continuous source).
	push := exec.Command(pushBin, "--file", ts, "--key", "demo", "--addr", fmt.Sprintf("127.0.0.1:%d", srtPort))
	push.Stdout, push.Stderr = nil, nil
	if err := push.Start(); err != nil {
		killProc(prism)
		return nil, fmt.Errorf("srt-push start: %w", err)
	}

	cleanEng, err := iscn.Build(iscn.Scenario{Seed: 0xC0FFEE})
	if err != nil {
		killProc(prism)
		killProc(push)
		return nil, err
	}
	rl, err := irelay.New(cleanEng, fmt.Sprintf("127.0.0.1:%d", wtPort), nil)
	if err != nil {
		killProc(prism)
		killProc(push)
		return nil, err
	}
	_, rp, _ := strings.Cut(rl.Addr(), ":")
	rport, _ := strconv.Atoi(rp)
	apiURL, _ := url.Parse(fmt.Sprintf("https://127.0.0.1:%d", apiPort))
	return &playerSession{relay: rl, relayPort: rport, prismAPI: apiURL, webDir: webDir, prism: prism, push: push}, nil
}

func (s *playerSession) shutdown() {
	killProc(s.push)
	killProc(s.prism)
	if s.relay != nil {
		s.relay.Close()
	}
}

// insecureTransport reaches Prism's self-signed HTTPS API.
var insecureTransport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // local harness

// handleCertHash returns Prism's real cert fingerprint but with the WebTransport
// addr rewritten to the impair relay's port, so the browser's WebTransport
// connects THROUGH the relay (the cert still matches — the relay just forwards
// QUIC). This is the whole trick that routes the rendered media through impair.
func (s *playerSession) handleCertHash(w http.ResponseWriter, r *http.Request) {
	req, _ := http.NewRequest(http.MethodGet, s.prismAPI.String()+"/api/cert-hash", nil)
	resp, err := insecureTransport.RoundTrip(req)
	if err != nil {
		http.Error(w, "cert-hash upstream: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	var ch map[string]any
	if json.NewDecoder(resp.Body).Decode(&ch) != nil {
		http.Error(w, "cert-hash decode", http.StatusBadGateway)
		return
	}
	ch["addr"] = fmt.Sprintf(":%d", s.relayPort) // <- browser connects to the relay
	respondJSON(w, ch)
}

// proxyAPI forwards the player's other /api/* calls (streams, srt-pull) to Prism.
func (s *playerSession) proxyAPI(w http.ResponseWriter, r *http.Request) {
	rp := httputil.NewSingleHostReverseProxy(s.prismAPI)
	rp.Transport = insecureTransport
	orig := rp.Director
	rp.Director = func(req *http.Request) { orig(req); req.Host = s.prismAPI.Host }
	rp.ServeHTTP(w, r)
}

// serveWeb serves Prism's player, injecting the impairment overlay into the
// index page; everything else is a static asset from web/dist.
func (s *playerSession) serveWeb(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" || r.URL.Path == "/index.html" {
		b, err := os.ReadFile(filepath.Join(s.webDir, "index.html"))
		if err != nil {
			http.Error(w, "index", http.StatusInternalServerError)
			return
		}
		html := strings.Replace(string(b), "</body>", playerOverlay+"</body>", 1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, html)
		return
	}
	http.FileServer(http.Dir(s.webDir)).ServeHTTP(w, r)
}

// --- impairment overlay API (toxics on S2C = Prism -> browser downlink) ---

func (s *playerSession) scenarioLocked() iscn.Scenario {
	stages := make([]iscn.Stage, len(s.toxics))
	for i, t := range s.toxics {
		stages[i] = t.stage()
	}
	return iscn.Scenario{Name: "player-snapshot", Seed: 0xC0FFEE, S2C: stages}
}

func (s *playerSession) rebuildLocked() error {
	eng, err := iscn.Build(s.scenarioLocked())
	if err != nil {
		return err
	}
	s.relay.SetEngine(eng)
	return nil
}

func (s *playerSession) indexOfLocked(id string) int {
	for i := range s.toxics {
		if s.toxics[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *playerSession) handleToxics(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		out := append([]toxic{}, s.toxics...)
		s.mu.Unlock()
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
		s.mu.Lock()
		s.nextID++
		t := toxic{ID: fmt.Sprintf("t%d", s.nextID), Kind: body.Kind, Params: def}
		s.toxics = append(s.toxics, t)
		err := s.rebuildLocked()
		s.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		respondJSON(w, t)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *playerSession) handleToxic(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/impair/toxics/")
	switch r.Method {
	case http.MethodPatch:
		var params map[string]float64
		if err := json.NewDecoder(r.Body).Decode(&params); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		idx := s.indexOfLocked(id)
		if idx < 0 {
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		for k, v := range params {
			s.toxics[idx].Params[k] = v
		}
		err := s.rebuildLocked()
		t := s.toxics[idx]
		s.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		respondJSON(w, t)
	case http.MethodDelete:
		s.mu.Lock()
		if idx := s.indexOfLocked(id); idx >= 0 {
			s.toxics = append(s.toxics[:idx], s.toxics[idx+1:]...)
			_ = s.rebuildLocked()
		}
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *playerSession) handleStats(w http.ResponseWriter, r *http.Request) {
	st := s.relay.Stats()
	s.mu.Lock()
	n := len(s.toxics)
	s.mu.Unlock()
	respondJSON(w, map[string]any{"toxics": n, "relayForwarded": st.Forwarded, "relayDropped": st.Dropped})
}

func portOnly(addr string) string {
	if _, p, ok := strings.Cut(addr, ":"); ok {
		return ":" + p
	}
	return addr
}
