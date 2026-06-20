package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	irelay "github.com/zsiec/impair/relay"
	iscn "github.com/zsiec/impair/scenario"
	istat "github.com/zsiec/impair/stat"
)

// runMoQPerf is the MoQ perf bench: the glass-to-glass MoQ path on a CLEAN relay
// (no impairment), reporting BOTH the application-level QoE startup/throughput
// the subscriber sees AND the wire-side one-way delay the relay attributes from
// its own ledger (the OWD-ledger decision, consumed here). Each metric carries a
// bootstrap-CI band over moqPerfReps runs. This is "where does the latency go" —
// glass-to-glass startup vs the relay's own residence — not a pass/fail matrix.
func runMoQPerf(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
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

	srvPort, err := freeUDPPort()
	if err != nil {
		return err
	}
	serverAddr := fmt.Sprintf("127.0.0.1:%d", srvPort)
	srv := exec.Command(srvBin, "-addr", serverAddr, "-stream", "file", "-rate", moqRate, ts)
	if err := srv.Start(); err != nil {
		return fmt.Errorf("moq-server start: %w", err)
	}
	defer killProc(srv)
	if !waitUDPBound(srvPort, 8*time.Second) {
		return fmt.Errorf("moq-server never bound %s", serverAddr)
	}
	time.Sleep(2 * time.Second) // let the demux fill the GOP cache

	var reps []moqPerfSample
	for i := 0; i < moqPerfReps; i++ {
		s := runMoQPerfCell(subBin, serverAddr)
		if s.err != "" {
			fmt.Printf("  rep %d: %s\n", i, s.err)
			continue
		}
		reps = append(reps, s)
		fmt.Printf("  rep %d: firstFrame=%.0fms firstKf=%.0fms thru=%.1fMbps relayResidence p50=%dµs p99=%dµs\n",
			i, s.firstFrameMs, s.firstKeyframeMs, s.throughputMbps, s.residenceP50Us, s.residenceP99Us)
	}
	if len(reps) < 2 {
		return fmt.Errorf("moq-perf: only %d usable reps", len(reps))
	}

	report := buildMoQPerfReport(reps)
	out := filepath.Join(outDir, "perf.json")
	if err := writeFile(out, func(f *os.File) error {
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}); err != nil {
		return err
	}
	printMoQPerfReport(report, out)
	return nil
}

const (
	moqPerfReps = 5
	moqPerfDur  = "15s"
)

type moqPerfSample struct {
	firstFrameMs, firstKeyframeMs, throughputMbps float64
	frames                                        int
	residenceP50Us, residenceP99Us, queueP50Us    int64
	err                                           string
}

// runMoQPerfCell runs one clean glass-to-glass rep with the relay ledger ON, and
// reads both the subscriber's QoE and the relay's wire-side OWD decomposition.
func runMoQPerfCell(subBin, serverAddr string) moqPerfSample {
	eng, err := iscn.Build(iscn.Scenario{Name: "perf-clean", Seed: 1}) // empty pipeline = identity (no delay)
	if err != nil {
		return moqPerfSample{err: "build: " + err.Error()}
	}
	rl, err := irelay.New(eng, serverAddr, nil, irelay.WithLedger(0))
	if err != nil {
		return moqPerfSample{err: "relay: " + err.Error()}
	}
	defer rl.Close()

	out, err := exec.Command(subBin, "-addr", rl.Addr(), "-stream", "file", "-dur", moqPerfDur).Output()
	if err != nil {
		return moqPerfSample{err: "moq-sub: " + err.Error()}
	}
	var st moqStats
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		return moqPerfSample{err: "parse: " + jerr.Error()}
	}

	// Wire-side OWD from the relay's own clock — on a clean (no-delay) path the
	// residence IS the relay's self-overhead contribution to one-way delay.
	d, _ := irelay.DecomposedOWD(rl.Ledger())
	return moqPerfSample{
		firstFrameMs:    st.FirstFrameMs,
		firstKeyframeMs: st.FirstKeyframeMs,
		throughputMbps:  metricBitrate(st),
		frames:          st.VideoFrames,
		residenceP50Us:  d.Residence.P50 / 1000,
		residenceP99Us:  d.Residence.P99 / 1000,
		queueP50Us:      d.Queue.P50 / 1000,
	}
}

// ciBand is a metric's mean + bootstrap 95% CI over the reps.
type ciBand struct {
	Mean float64 `json:"mean"`
	Lo   float64 `json:"lo"`
	Hi   float64 `json:"hi"`
}

type moqPerfReport struct {
	Reps            int    `json:"reps"`
	Generated       string `json:"generated"`
	FirstFrameMs    ciBand `json:"firstFrameMs"`    // glass-to-glass startup latency
	FirstKeyframeMs ciBand `json:"firstKeyframeMs"` // decodable startup
	ThroughputMbps  ciBand `json:"throughputMbps"`  // sustained glass-to-glass
	RelayResP50Us   ciBand `json:"relayResidenceP50Us"`
	RelayResP99Us   ciBand `json:"relayResidenceP99Us"`
}

func band(xs []float64) ciBand {
	ci := istat.BootstrapMeanCI(xs, 0.025, 2000, 1)
	return ciBand{Mean: round2(ci.Mean), Lo: round2(ci.Lo), Hi: round2(ci.Hi)}
}

func buildMoQPerfReport(reps []moqPerfSample) moqPerfReport {
	col := func(f func(moqPerfSample) float64) []float64 {
		xs := make([]float64, len(reps))
		for i, r := range reps {
			xs[i] = f(r)
		}
		return xs
	}
	return moqPerfReport{
		Reps:            len(reps),
		Generated:       time.Now().UTC().Format(time.RFC3339),
		FirstFrameMs:    band(col(func(s moqPerfSample) float64 { return s.firstFrameMs })),
		FirstKeyframeMs: band(col(func(s moqPerfSample) float64 { return s.firstKeyframeMs })),
		ThroughputMbps:  band(col(func(s moqPerfSample) float64 { return s.throughputMbps })),
		RelayResP50Us:   band(col(func(s moqPerfSample) float64 { return float64(s.residenceP50Us) })),
		RelayResP99Us:   band(col(func(s moqPerfSample) float64 { return float64(s.residenceP99Us) })),
	}
}

func printMoQPerfReport(r moqPerfReport, path string) {
	row := func(name string, b ciBand, unit string) {
		fmt.Printf("  %-26s %8.1f  CI[%.1f, %.1f] %s\n", name, b.Mean, b.Lo, b.Hi, unit)
	}
	fmt.Printf("\nMoQ glass-to-glass perf (%d reps, clean relay, bootstrap 95%% CI):\n", r.Reps)
	row("first frame (startup)", r.FirstFrameMs, "ms")
	row("first keyframe (decodable)", r.FirstKeyframeMs, "ms")
	row("sustained throughput", r.ThroughputMbps, "Mbps")
	row("relay residence p50", r.RelayResP50Us, "µs  (wire-side OWD, ledger)")
	row("relay residence p99", r.RelayResP99Us, "µs  (wire-side OWD, ledger)")
	fmt.Printf("\nperf: %s\n", path)
}
