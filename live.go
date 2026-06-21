package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	irelay "github.com/zsiec/impair/relay"
	iscn "github.com/zsiec/impair/scenario"
	iwire "github.com/zsiec/impair/wire"
)

// runLive starts the Live Control console (P4.3): a real gosrt stream flows
// continuously through a swappable-engine relay, and the impairment is a stack of
// runtime-mutable "toxics" (cell instances) tuned live via a Toxiproxy-style CRUD
// API + UI sliders. Add loss and watch SRT's ARQ retransmits climb while delivery
// holds; push past the latency budget and watch delivery collapse. A live-mutated
// run is NOT bit-deterministic (the impairment changes mid-stream) — the console
// says so — but POST /api/snapshot crystallizes the current stack into a
// committable, replayable scenario.
func runLive(addr string) error {
	sess, err := startLive(0xC0FFEE)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(liveHTML))
	})
	mux.HandleFunc("/api/toxics", sess.handleToxics)
	mux.HandleFunc("/api/toxics/", sess.handleToxic)
	mux.HandleFunc("/api/stats", sess.handleStats)
	mux.HandleFunc("/api/snapshot", sess.handleSnapshot)
	fmt.Printf("Live Control console: http://%s  (Ctrl-C to stop)\n", addr)
	return http.ListenAndServe(addr, mux)
}

// --- toxic model ---

type toxic struct {
	ID     string             `json:"id"`
	Kind   string             `json:"kind"`
	Params map[string]float64 `json:"params"`
}

func (t toxic) stage() iscn.Stage {
	p := t.Params
	switch t.Kind {
	case "loss":
		return iscn.Stage{Loss: &iscn.LossParams{P: p["p"]}}
	case "ge":
		return iscn.Stage{GE: &iscn.GEParams{P: p["p"], R: p["r"], H: p["h"], K: p["k"]}}
	case "delay":
		dist := ""
		if p["jitterMs"] > 0 {
			dist = "uniform"
		}
		return iscn.Stage{Delay: &iscn.DelayParams{BaseMs: p["baseMs"], JitterMs: p["jitterMs"], Distribution: dist}}
	case "reorder":
		return iscn.Stage{Reorder: &iscn.ReorderParams{ReorderPct: p["reorderPct"], GapMs: p["gapMs"], DupPct: p["dupPct"]}}
	case "corrupt":
		return iscn.Stage{Corrupt: &iscn.CorruptParams{Pct: p["pct"]}}
	case "ratelimit":
		return iscn.Stage{RateLimit: &iscn.RateLimitParams{RateMbps: p["rateMbps"], QueueBytes: int64(p["queueBytes"])}}
	}
	return iscn.Stage{}
}

func defaultToxic(kind string) map[string]float64 {
	switch kind {
	case "loss":
		return map[string]float64{"p": 0.02}
	case "ge":
		return map[string]float64{"p": 0.02, "r": 0.5, "h": 1, "k": 0}
	case "delay":
		return map[string]float64{"baseMs": 30, "jitterMs": 0}
	case "reorder":
		return map[string]float64{"reorderPct": 0.03, "gapMs": 5, "dupPct": 0}
	case "corrupt":
		return map[string]float64{"pct": 0.001}
	case "ratelimit":
		return map[string]float64{"rateMbps": 8, "queueBytes": 64000}
	}
	return nil
}

// --- session ---

type sample struct {
	DeliveryPct float64 `json:"deliveryPct"`
	GoodputMbps float64 `json:"goodputMbps"`
	Retransmits int     `json:"retransmits"`
}

type liveSession struct {
	seed  int64
	relay *irelay.Relay
	obs   *iwire.Observer

	mu     sync.Mutex
	toxics []toxic
	nextID int
	series []sample

	sent, delivered, deliveredBytes atomic.Uint64
	rttCenti                        atomic.Uint64 // RTT ms * 100

	// previous-tick window snapshot (touched only by the sampler goroutine)
	prevSent, prevDeliv, prevBytes uint64
}

func startLive(seed int64) (*liveSession, error) {
	base := scenario{enc: "none", mode: "live", payload: transitPayload, latency: 120 * time.Millisecond}
	ln, err := gosrtTransport{}.listen("127.0.0.1:0", base)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	cleanEng, err := iscn.Build(iscn.Scenario{Seed: seed}) // empty pipeline = identity passthrough
	if err != nil {
		return nil, fmt.Errorf("engine: %w", err)
	}
	obs := iwire.NewObserver()
	rl, err := irelay.New(cleanEng, ln.addr(), obs.Observe)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	s := &liveSession{seed: seed, relay: rl, obs: obs}

	// Sink: accept the gosrt session and drain it forever, counting delivery.
	go func() {
		conn, err := ln.accept()
		if err != nil {
			return
		}
		buf := make([]byte, base.payload*2)
		for {
			n, rerr := conn.Read(buf)
			if n >= 8 {
				s.delivered.Add(1)
				s.deliveredBytes.Add(uint64(n))
			}
			if rerr != nil {
				return
			}
		}
	}()

	// Source: dial the relay and stream a paced seq-tagged feed forever.
	go func() {
		var sender benchConn
		for i := 0; i < 50; i++ {
			sender, err = gosrtTransport{}.dial(rl.Addr(), base)
			if err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if sender == nil {
			return
		}
		const rate = 6e6 / 8.0 // ~6 Mbps, below the relay's headroom so impairment drives the result
		start := time.Now()
		var sentBytes float64
		msg := make([]byte, base.payload)
		var i uint32
		for {
			if d := time.Until(start.Add(time.Duration(sentBytes / rate * float64(time.Second)))); d > 0 {
				time.Sleep(d)
			}
			binary.BigEndian.PutUint32(msg[0:4], i)
			binary.BigEndian.PutUint32(msg[4:8], i^contentMask)
			if _, werr := sender.Write(msg); werr != nil {
				return
			}
			s.sent.Add(1)
			sentBytes += float64(len(msg))
			i++
			if i%64 == 0 {
				s.rttCenti.Store(uint64(sender.stats().rttMS * 100))
			}
		}
	}()

	go s.sampler()
	return s, nil
}

// sampler windows the counters every 500ms into a rolling series for the live
// chart: delivery% and goodput over the last window, plus cumulative retransmits.
func (s *liveSession) sampler() {
	const winSec = 0.5
	tick := time.NewTicker(time.Duration(winSec * float64(time.Second)))
	defer tick.Stop()
	for range tick.C {
		sent, deliv, bytes := s.sent.Load(), s.delivered.Load(), s.deliveredBytes.Load()
		retr := s.obs.Observation().Retransmitted
		dSent, dDeliv, dBytes := sent-s.prevSent, deliv-s.prevDeliv, bytes-s.prevBytes
		s.prevSent, s.prevDeliv, s.prevBytes = sent, deliv, bytes

		pct := 100.0
		if dSent > 0 {
			pct = clampPct(100 * float64(dDeliv) / float64(dSent))
		}
		goodput := round2(float64(dBytes) * 8 / 1e6 / winSec)

		s.mu.Lock()
		s.series = append(s.series, sample{DeliveryPct: pct, GoodputMbps: goodput, Retransmits: retr})
		if len(s.series) > 120 {
			s.series = s.series[len(s.series)-120:]
		}
		s.mu.Unlock()
	}
}

// rebuildLocked rebuilds the engine from the current toxic stack and swaps it
// into the live relay. Caller holds s.mu.
func (s *liveSession) rebuildLocked() error {
	eng, err := iscn.Build(s.scenarioLocked())
	if err != nil {
		return err
	}
	s.relay.SetEngine(eng)
	return nil
}

func (s *liveSession) scenarioLocked() iscn.Scenario {
	stages := make([]iscn.Stage, len(s.toxics))
	for i, t := range s.toxics {
		stages[i] = t.stage()
	}
	return iscn.Scenario{Name: "live-snapshot", Seed: s.seed, Pipeline: stages}
}

func (s *liveSession) indexOfLocked(id string) int {
	for i := range s.toxics {
		if s.toxics[i].ID == id {
			return i
		}
	}
	return -1
}

// --- HTTP handlers ---

func (s *liveSession) handleToxics(w http.ResponseWriter, r *http.Request) {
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
			http.Error(w, "unknown toxic kind: "+body.Kind, http.StatusBadRequest)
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

func (s *liveSession) handleToxic(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/toxics/")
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

func (s *liveSession) handleStats(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	series := append([]sample(nil), s.series...)
	nTox := len(s.toxics)
	s.mu.Unlock()
	obs := s.obs.Observation()
	rl := s.relay.Stats()
	cur := sample{DeliveryPct: 100}
	if len(series) > 0 {
		cur = series[len(series)-1]
	}
	respondJSON(w, map[string]any{
		"seed":           s.seed,
		"toxics":         nTox,
		"sent":           s.sent.Load(),
		"delivered":      s.delivered.Load(),
		"relayForwarded": rl.Forwarded,
		"relayDropped":   rl.Dropped,
		"naks":           obs.RetransReqs,
		"retransmits":    obs.Retransmitted,
		"acks":           obs.ACKs,
		"deliveryPct":    cur.DeliveryPct,
		"goodputMbps":    cur.GoodputMbps,
		"rttMs":          float64(s.rttCenti.Load()) / 100,
		"series":         series,
	})
}

func (s *liveSession) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	scn := s.scenarioLocked()
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(scn)
}

func respondJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func clampPct(p float64) float64 {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return round2(p)
}
