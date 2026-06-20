package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	irelay "github.com/zsiec/impair/relay"
	iscn "github.com/zsiec/impair/scenario"
)

// runMoQLive is the MoQ Live Control console (P4.4 fused with P4.3): real Prism
// MoQ media flows continuously — moq-server (raw QUIC, looping the bundled stream)
// → a SWAPPABLE-engine impair relay → a headless subscriber — and the downlink
// impairment is a stack of runtime-mutable "toxics" tuned live via the same
// Toxiproxy-style CRUD UI as -live. Drag downlink loss up and watch the
// glass-to-glass picture thin out (fps/keyframes fall) AND go out of sync (the
// A/V-skew gauge climbs, audio outlives video) in real time — the moat P3.2
// quantified, now interactive. POST /api/snapshot crystallizes the live toxic
// stack into a committable S2C scenario.
func runMoQLive(addr string) error {
	prismDir := os.Getenv("PRISM_DIR")
	if prismDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			prismDir = filepath.Join(home, "dev", "prism")
		}
	}
	ts := filepath.Join(prismDir, "test", "harness", "BigBuckBunny_256x144-24fps.ts")
	if !isFile(ts) {
		return fmt.Errorf("Prism stream not found at %s; set $PRISM_DIR", ts)
	}
	srvBin, err := goBuild(prismDir, "moq-server", "./cmd/moq-server")
	if err != nil {
		return err
	}
	subBin, err := goBuild(prismDir, "moq-sub", "./cmd/moq-sub")
	if err != nil {
		return err
	}

	sess, err := startMoQLive(srvBin, subBin, ts)
	if err != nil {
		return err
	}
	// Kill the Prism subprocesses on Ctrl-C (they outlive a deferred cleanup).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); sess.shutdown(); os.Exit(0) }()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(moqLiveHTML))
	})
	mux.HandleFunc("/api/toxics", sess.handleToxics)
	mux.HandleFunc("/api/toxics/", sess.handleToxic)
	mux.HandleFunc("/api/stats", sess.handleStats)
	mux.HandleFunc("/api/snapshot", sess.handleSnapshot)
	fmt.Printf("MoQ Live Control console: http://%s  (Ctrl-C to stop)\n", addr)
	return http.ListenAndServe(addr, mux)
}

// --- session ---

type moqSample struct {
	Fps          float64 `json:"fps"`
	KeyframeFps  float64 `json:"keyframeFps"`
	BitrateMbps  float64 `json:"bitrateMbps"`
	AvSkewMs     float64 `json:"avSkewMs"`
	AvValid      bool    `json:"avValid"`
	DeliveredPct float64 `json:"deliveredPct"` // current fps vs the clean-baseline fps
}

type moqLiveSession struct {
	seed       int64
	relay      *irelay.Relay
	serverAddr string
	srv, sub   *exec.Cmd

	mu       sync.Mutex
	toxics   []toxic
	nextID   int
	series   []moqSample
	last     moqStats // latest cumulative snapshot from moq-sub
	baseline float64  // clean-baseline fps (frozen once a toxic is added)

	// window state for the stdout reader
	prevFrames, prevKf int
	prevBytes          int64
	prevElapsed        float64
}

func startMoQLive(srvBin, subBin, ts string) (*moqLiveSession, error) {
	srvPort, err := freeUDPPort()
	if err != nil {
		return nil, err
	}
	serverAddr := fmt.Sprintf("127.0.0.1:%d", srvPort)
	srv := exec.Command(srvBin, "-addr", serverAddr, "-stream", "file", "-rate", moqRate, ts)
	if err := srv.Start(); err != nil {
		return nil, fmt.Errorf("moq-server start: %w", err)
	}
	if !waitUDPBound(srvPort, 8*time.Second) {
		killProc(srv)
		return nil, fmt.Errorf("moq-server never bound %s", serverAddr)
	}
	time.Sleep(2 * time.Second) // let the demux fill the GOP cache

	cleanEng, err := iscn.Build(iscn.Scenario{Seed: 0xC0FFEE}) // identity passthrough
	if err != nil {
		killProc(srv)
		return nil, fmt.Errorf("engine: %w", err)
	}
	rl, err := irelay.New(cleanEng, serverAddr, nil)
	if err != nil {
		killProc(srv)
		return nil, fmt.Errorf("relay: %w", err)
	}
	s := &moqLiveSession{seed: 0xC0FFEE, relay: rl, serverAddr: serverAddr, srv: srv}

	// Subscriber: pull through the relay forever (a long -dur), streaming a
	// cumulative Stats snapshot every 500ms which we window into live rates.
	sub := exec.Command(subBin, "-addr", rl.Addr(), "-stream", "file", "-dur", "24h", "-interval", "500ms")
	stdout, err := sub.StdoutPipe()
	if err != nil {
		killProc(srv)
		return nil, err
	}
	if err := sub.Start(); err != nil {
		killProc(srv)
		return nil, fmt.Errorf("moq-sub start: %w", err)
	}
	s.sub = sub
	go s.read(stdout)
	return s, nil
}

// read consumes moq-sub's one-line JSON snapshots and windows each against the
// previous into a live sample (fps / keyframe-fps / bitrate / A/V skew).
func (s *moqLiveSession) read(stdout interface{ Read([]byte) (int, error) }) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		var st moqStats
		if json.Unmarshal(sc.Bytes(), &st) != nil {
			continue
		}
		s.mu.Lock()
		dt := st.ElapsedSec - s.prevElapsed
		if dt <= 0 {
			dt = 0.5
		}
		fps := float64(st.VideoFrames-s.prevFrames) / dt
		kfps := float64(st.KeyFrames-s.prevKf) / dt
		mbps := round2(float64(st.Bytes-s.prevBytes) * 8 / 1e6 / dt)
		s.prevFrames, s.prevKf, s.prevBytes, s.prevElapsed = st.VideoFrames, st.KeyFrames, st.Bytes, st.ElapsedSec
		s.last = st

		// Baseline fps tracks the clean stream; freezes once impairment is added.
		if len(s.toxics) == 0 && fps > 1 {
			if s.baseline == 0 {
				s.baseline = fps
			} else {
				s.baseline = 0.7*s.baseline + 0.3*fps // EWMA while clean
			}
		}
		pct := 100.0
		if s.baseline > 0 {
			pct = clampPct(100 * fps / s.baseline)
		}
		s.series = append(s.series, moqSample{
			Fps: round2(fps), KeyframeFps: round2(kfps), BitrateMbps: mbps,
			AvSkewMs: st.AVSkewMs, AvValid: st.AVValid, DeliveredPct: pct,
		})
		if len(s.series) > 120 {
			s.series = s.series[len(s.series)-120:]
		}
		s.mu.Unlock()
	}
}

func (s *moqLiveSession) shutdown() {
	killProc(s.sub)
	killProc(s.srv)
	if s.relay != nil {
		s.relay.Close()
	}
}

// --- toxic stack (downlink-only: toxics impair S2C, the relay->subscriber path) ---

func (s *moqLiveSession) scenarioLocked() iscn.Scenario {
	stages := make([]iscn.Stage, len(s.toxics))
	for i, t := range s.toxics {
		stages[i] = t.stage()
	}
	return iscn.Scenario{Name: "moq-live-snapshot", Seed: s.seed, S2C: stages}
}

func (s *moqLiveSession) rebuildLocked() error {
	eng, err := iscn.Build(s.scenarioLocked())
	if err != nil {
		return err
	}
	s.relay.SetEngine(eng)
	return nil
}

func (s *moqLiveSession) indexOfLocked(id string) int {
	for i := range s.toxics {
		if s.toxics[i].ID == id {
			return i
		}
	}
	return -1
}

// --- HTTP handlers (mirror the -live console's toxic CRUD) ---

func (s *moqLiveSession) handleToxics(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		out := append([]toxic(nil), s.toxics...)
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

func (s *moqLiveSession) handleToxic(w http.ResponseWriter, r *http.Request) {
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

func (s *moqLiveSession) handleStats(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	series := append([]moqSample(nil), s.series...)
	nTox := len(s.toxics)
	last := s.last
	base := s.baseline
	s.mu.Unlock()
	rl := s.relay.Stats()
	cur := moqSample{DeliveredPct: 100}
	if len(series) > 0 {
		cur = series[len(series)-1]
	}
	respondJSON(w, map[string]any{
		"seed":         s.seed,
		"toxics":       nTox,
		"videoFrames":  last.VideoFrames,
		"keyFrames":    last.KeyFrames,
		"audioFrames":  last.AudioFrames,
		"relayDropped": rl.Dropped,
		"relayFwd":     rl.Forwarded,
		"fps":          cur.Fps,
		"keyframeFps":  cur.KeyframeFps,
		"bitrateMbps":  cur.BitrateMbps,
		"avSkewMs":     cur.AvSkewMs,
		"avValid":      cur.AvValid,
		"deliveredPct": cur.DeliveredPct,
		"baselineFps":  round2(base),
		"series":       series,
	})
}

func (s *moqLiveSession) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	scn := s.scenarioLocked()
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(scn)
}
