package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// runCockpit (P4 run-launcher) turns the static Signal Bench dashboard into a
// live cockpit: it serves the aggregated dashboard AND can KICK OFF a capability
// matrix run (txbench -transit/-rist/-moq/... as a subprocess), streaming the
// run's console output, and regenerates the dashboard from fresh artifacts when
// it finishes. The dashboard's launcher bar appears only when this API is present
// (it probes /api/run/targets), so the committed static file is unaffected.
func runCockpit(addr, dataDir string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate self: %w", err)
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs // absolute so the run subprocess + dashboard regen agree regardless of CWD
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	c := &cockpit{dataDir: dataDir, self: self}
	mux := http.NewServeMux()
	mux.HandleFunc("/", c.serveDashboard)
	mux.HandleFunc("/api/run/targets", c.handleTargets)
	mux.HandleFunc("/api/run", c.handleRun)
	mux.HandleFunc("/api/run/status", c.handleStatus)
	fmt.Printf("Signal Bench cockpit: http://%s  (Ctrl-C to stop)\n", addr)
	fmt.Printf("  run-launcher targets: ")
	for _, t := range cockpitTargets {
		fmt.Printf("%s ", t.key)
	}
	fmt.Println()
	return http.ListenAndServe(addr, mux)
}

type runTarget struct {
	key, label, flag, dir string
}

// cockpitTargets maps each launchable matrix to its txbench flag + artifact dir.
var cockpitTargets = []runTarget{
	{"transit", "SRT conformance", "-transit", "transit"},
	{"rist", "RIST cross-impl", "-rist", "rist"},
	{"bond", "SMPTE 2022-7 bonding", "-bond", "bond"},
	{"fec", "SMPTE 2022-1 FEC", "-fec", "fec"},
	{"tier1", "RIST Tier-1", "-rist-tier1", "tier1"},
	{"moq", "MoQ — Prism", "-moq", "moq"},
	{"moqrs", "MoQ — moq-rs", "-moqrs", "moqrs"},
}

type cockpit struct {
	dataDir, self string

	mu      sync.Mutex
	running string
	log     strings.Builder
	done    bool
	started time.Time

	// LIVE mode: a lazily-booted embedded player session (Prism WebCodecs video
	// through a relay + the toxic-fader control plane), served on its own port and
	// iframed by the console.
	liveMu       sync.Mutex
	liveURL      string
	liveErr      string
	liveStarting bool
	liveImpl     string            // current implementation under test: gosrt | srtgo | ristgo | prism
	liveParams   map[string]string // current per-impl tuned knobs
	liveParamSig string            // signature of (impl, params) for re-arm detection
	liveSess     *playerSession

	// COMPARE mode: several player subjects booted at once, all driven by ONE
	// shared toxic stack (same seed) so they face the identical test side by side.
	cmpMu       sync.Mutex
	cmpStarting bool
	cmpErr      string
	cmpSig      string // sorted impl set, for re-arm detection
	cmpSubjects []*cmpSubject
	cmpToxics   []toxic
	cmpNextID   int
}

// serveDashboard regenerates the aggregated dashboard from the current artifacts
// and serves it (so a just-finished run is reflected on reload).
func (c *cockpit) serveDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if err := runDashboard(c.dataDir); err != nil {
		http.Error(w, "regenerate dashboard: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.ServeFile(w, r, filepath.Join(c.dataDir, "dashboard.html"))
}

func (c *cockpit) handleTargets(w http.ResponseWriter, r *http.Request) {
	out := make([]map[string]any, 0, len(cockpitTargets))
	for _, t := range cockpitTargets {
		_, err := os.Stat(filepath.Join(c.dataDir, t.dir, "matrix.json"))
		out = append(out, map[string]any{"key": t.key, "label": t.label, "hasData": err == nil})
	}
	respondJSON(w, out)
}

func (c *cockpit) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Target string `json:"target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var tgt *runTarget
	for i := range cockpitTargets {
		if cockpitTargets[i].key == body.Target {
			tgt = &cockpitTargets[i]
			break
		}
	}
	if tgt == nil {
		http.Error(w, "unknown target: "+body.Target, http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	if c.running != "" {
		c.mu.Unlock()
		http.Error(w, "a run is already in progress: "+c.running, http.StatusConflict)
		return
	}
	c.running = tgt.key
	c.done = false
	c.started = time.Now()
	c.log.Reset()
	c.log.WriteString("$ txbench " + tgt.flag + " " + filepath.Join(c.dataDir, tgt.dir) + "\n")
	c.mu.Unlock()

	go c.exec(*tgt)
	respondJSON(w, map[string]any{"started": tgt.key})
}

// exec runs the matrix subprocess, appending its combined output to the live log.
func (c *cockpit) exec(t runTarget) {
	cmd := exec.Command(c.self, t.flag, filepath.Join(c.dataDir, t.dir))
	cmd.Dir = filepath.Dir(c.self)
	pipe, _ := cmd.StdoutPipe()
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		c.finish("failed to start: " + err.Error())
		return
	}
	buf := make([]byte, 4096)
	for {
		n, err := pipe.Read(buf)
		if n > 0 {
			c.mu.Lock()
			c.log.Write(buf[:n])
			c.mu.Unlock()
		}
		if err != nil {
			break
		}
	}
	msg := "done"
	if err := cmd.Wait(); err != nil {
		msg = "exited: " + err.Error()
	}
	c.finish(msg)
}

func (c *cockpit) finish(msg string) {
	c.mu.Lock()
	c.log.WriteString("\n— " + msg + " —\n")
	c.running = ""
	c.done = true
	c.mu.Unlock()
}

func (c *cockpit) handleStatus(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	running := c.running
	done := c.done
	logTail := c.log.String()
	elapsed := 0.0
	if !c.started.IsZero() {
		elapsed = round2(time.Since(c.started).Seconds())
	}
	c.mu.Unlock()
	if len(logTail) > 8000 { // cap payload; keep the tail
		logTail = "…\n" + logTail[len(logTail)-8000:]
	}
	respondJSON(w, map[string]any{
		"running": running,
		"done":    done,
		"elapsed": elapsed,
		"log":     logTail,
	})
}
