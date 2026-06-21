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
	"strings"
	"sync"
	"syscall"
	"time"

	iscn "github.com/zsiec/impair/scenario"
)

// runPlayer is the embedded-player demo (P4.4): Prism's real WebCodecs browser
// player fed by an IMPAIRED CONTRIBUTION leg. We run Prism's WebTransport server +
// SRT push of the bundled stream, but put a swappable-engine relay on the SRT
// CONTRIBUTION (first mile) — srt-push feeds Prism THROUGH the relay — while the
// MoQ-over-QUIC downlink to the browser stays clean. So the toxic faders stress
// the uplink the transport must defend: SRT's ARQ recovers until you exceed its
// latency/buffer budget, then the rendered picture breaks. The realistic
// broadcast topology (a lossy contribution into a good delivery network).
//
// Must be viewed in a real browser (WebTransport is a secure-context API — use
// the printed http://127.0.0.1 URL).
func runPlayer(addr string) error {
	sess, err := preparePlayerSession("gosrt", defaultParams("gosrt"))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); sess.shutdown(); os.Exit(0) }()

	fmt.Printf("Embedded player (Prism WebCodecs · impaired SRT contribution -> clean MoQ downlink):\n")
	fmt.Printf("  open  http://127.0.0.1%s/?stream=demo   in a WebTransport browser (Chrome/Edge)\n", portOnly(addr))
	fmt.Printf("  (127.0.0.1 is a secure context, so WebTransport works without TLS on this control plane)\n")
	return http.ListenAndServe(addr, withCOI(playerMux(sess)))
}

// preparePlayerSession resolves Prism, builds it, and starts the live pipeline
// with the given implementation and its tuned params. Shared by -player and the
// console's LIVE mode. An unknown impl defaults to gosrt.
func preparePlayerSession(impl string, params map[string]string) (*playerSession, error) {
	if !validImpl(impl) {
		impl = "gosrt"
	}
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
	return startPlayer(prismBin, ts, webDir, impl, params)
}

// playerMux wires the player session's routes: the cert-hash (clean downlink
// addr), the Prism API proxy, the toxic-stack control plane, and the injected
// player page.
func playerMux(sess *playerSession) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/cert-hash", sess.handleCertHash) // clean WebTransport addr
	mux.HandleFunc("/api/", sess.proxyAPI)                // other /api/* -> Prism
	mux.HandleFunc("/impair/toxics", sess.handleToxics)
	mux.HandleFunc("/impair/toxics/", sess.handleToxic)
	mux.HandleFunc("/impair/stats", sess.handleStats)
	mux.HandleFunc("/", sess.serveWeb) // injected player + static assets
	return mux
}

type playerSession struct {
	relay         contribRelay // the live-tunable impaired relay (faders)
	impl          string       // implementation under test: gosrt | srtgo | ristgo | prism
	deliveryAddr  string       // addr the browser dials (cert-hash): clean WT, or the downlink relay for MoQ
	wtPort        int          // Prism's real WebTransport port
	prismAPI      *url.URL     // Prism's HTTPS API base
	webDir        string
	prism         *exec.Cmd
	prismStdin    io.WriteCloser // the recovered-TS sink Prism ingests
	contribCancel context.CancelFunc
	contribClose  func()

	mu     sync.Mutex
	toxics []toxic
	nextID int
}

// startPlayer boots Prism (clean MoQ downlink + stdin ingest) and the impaired
// leg for impl, piping the recovered TS into Prism's stdin.
func startPlayer(prismBin, ts, webDir, impl string, params map[string]string) (*playerSession, error) {
	proto := implProto(impl)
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
		"STDIN_KEY=demo",
		"STDIN_PROTO="+contribLabel(proto),
	)
	stdin, err := prism.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("prism stdin: %w", err)
	}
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

	// Wire the impaired leg for the chosen transport. SRT/RIST impair the
	// CONTRIBUTION (relay upstream of Prism, recovered TS into stdin, clean
	// downlink); MoQ impairs the DELIVERY (clean contribution into stdin, relay on
	// the WebTransport downlink the browser connects through).
	ctx, cancel := context.WithCancel(context.Background())
	cleanEng, err := iscn.Build(iscn.Scenario{Seed: 0xC0FFEE})
	if err != nil {
		cancel()
		killProc(prism)
		return nil, err
	}
	var relay contribRelay
	var contribClose func()
	deliveryAddr := fmt.Sprintf(":%d", wtPort) // clean downlink (contribution modes)
	if proto == "moq" {
		rate := pFloat(params, "contrib_rate", 0) * 1e6 / 8 // 0 = realtime (PCR-paced)
		relay, deliveryAddr, contribClose, err = startMoQDelivery(ctx, cleanEng, wtPort, ts, stdin, rate)
	} else {
		relay, contribClose, err = startContribution(ctx, impl, ts, stdin, params)
	}
	if err != nil {
		cancel()
		killProc(prism)
		return nil, fmt.Errorf("%s leg: %w", impl, err)
	}

	apiURL, _ := url.Parse(fmt.Sprintf("https://127.0.0.1:%d", apiPort))
	return &playerSession{
		relay: relay, impl: impl, deliveryAddr: deliveryAddr, wtPort: wtPort,
		prismAPI: apiURL, webDir: webDir,
		prism: prism, prismStdin: stdin, contribCancel: cancel, contribClose: contribClose,
	}, nil
}

func (s *playerSession) shutdown() {
	if s.contribCancel != nil {
		s.contribCancel()
	}
	if s.contribClose != nil {
		s.contribClose()
	}
	if s.prismStdin != nil {
		_ = s.prismStdin.Close()
	}
	killProc(s.prism)
}

// insecureTransport reaches Prism's self-signed HTTPS API.
var insecureTransport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // local harness

// handleCertHash returns Prism's real cert fingerprint and its true WebTransport
// addr, so the browser connects DIRECTLY to Prism's clean MoQ downlink. (The
// relay now sits on the contribution leg, not here — the delivery network is
// assumed good; the contribution first mile is what we impair.)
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
	ch["addr"] = s.deliveryAddr // clean WT (SRT/RIST) or the downlink relay (MoQ)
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
		overlay := strings.Replace(playerOverlay, "__LEG__", contribLeg(implProto(s.impl)), 1)
		html := strings.Replace(string(b), "</body>", overlay+"</body>", 1)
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
	if implProto(s.impl) == "moq" {
		// Impair S2C — the MoQ downlink media (Prism -> browser); the QUIC ACK
		// uplink stays clean, so the collapse is QUIC's HOL-blocking, not starvation.
		return iscn.Scenario{Name: "player-snapshot", Seed: 0xC0FFEE, S2C: stages}
	}
	// Impair C2S — the contribution forward path (sender -> Prism). The ARQ return
	// path (Prism -> sender) stays clean so the transport can actually recover.
	return iscn.Scenario{Name: "player-snapshot", Seed: 0xC0FFEE, C2S: stages}
}

func (s *playerSession) rebuildLocked() error {
	eng, err := iscn.Build(s.scenarioLocked())
	if err != nil {
		return err
	}
	s.relay.setEngine(eng)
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
	fwd, dropped := s.relay.relayStats()
	s.mu.Lock()
	n := len(s.toxics)
	s.mu.Unlock()
	out := map[string]any{"toxics": n, "relayForwarded": fwd, "relayDropped": dropped}
	if snap, ok := s.relay.recovery(); ok { // in-process impls report ARQ/FEC/loss
		out["arq"], out["fec"], out["lost"] = snap.arq, snap.fec, snap.lost
	}
	respondJSON(w, out)
}

func portOnly(addr string) string {
	if _, p, ok := strings.Cut(addr, ":"); ok {
		return ":" + p
	}
	return addr
}
