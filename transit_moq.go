package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	irelay "github.com/zsiec/impair/relay"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iscn "github.com/zsiec/impair/scenario"
)

// moqStats mirrors prism/moqclient.Stats (the moq-sub JSON output).
type moqStats struct {
	VideoFrames     int     `json:"videoFrames"`
	KeyFrames       int     `json:"keyFrames"`
	Groups          int     `json:"groups"`
	Bytes           int64   `json:"bytes"`
	FirstFrameMs    float64 `json:"firstFrameMs"`
	FirstKeyframeMs float64 `json:"firstKeyframeMs"`
	ElapsedSec      float64 `json:"elapsedSec"`
	relayDropped    uint64
	err             string
}

const moqRate = "8"  // ingest pacing, Mbps
const moqDur = "12s" // subscribe window (long enough that QUIC startup is a small fraction)

// runMoQ is the P3 MoQ glass-to-glass vertical: a real Prism MoQ pipeline serves
// a media stream over raw QUIC, a headless Go subscriber pulls it THROUGH the
// deterministic impair relay (which impairs the QUIC datagrams), and we grade
// what survives — frames/keyframes delivered, vs a clean baseline. This is the
// cross-protocol payoff: SRT + RIST + MoQ behind the same seeded relay. The
// media plane is opaque (encrypted QUIC), so the verdict is glass-to-glass QoE
// (did the picture survive), not the wire.
func runMoQ(outDir string) error {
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
		r := ires.Result{Lib: "prism-moq", Scenario: "clean",
			Checks: []ires.Check{{Name: "available", Verdict: ires.Unsupported, Detail: "Prism not found; set $PRISM_DIR (need cmd/moq-server, cmd/moq-sub, test/harness/*.ts)"}}}
		return writeMoQMatrix(outDir, []ires.Result{r})
	}

	srvBin, err := goBuild(prismDir, "moq-server", "./cmd/moq-server")
	if err != nil {
		return err
	}
	subBin, err := goBuild(prismDir, "moq-sub", "./cmd/moq-sub")
	if err != nil {
		return err
	}

	// Start the raw-QUIC MoQ server once (it loops the file, so media is always
	// available); every scenario's relay forwards to it.
	srvPort, err := freeUDPPort()
	if err != nil {
		return err
	}
	serverAddr := fmt.Sprintf("127.0.0.1:%d", srvPort)
	srv := exec.Command(srvBin, "-addr", serverAddr, "-stream", "file", "-rate", moqRate, ts)
	srv.Stderr = nil
	if err := srv.Start(); err != nil {
		return fmt.Errorf("moq-server start: %w", err)
	}
	defer killProc(srv)
	if !waitUDPBound(srvPort, 8*time.Second) {
		return fmt.Errorf("moq-server never bound %s", serverAddr)
	}
	time.Sleep(2 * time.Second) // let the demux fill the GOP cache

	var results []ires.Result
	var baseline int
	emit := func(r ires.Result) {
		results = append(results, r)
		fmt.Printf("%-10s %-16s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	for _, s := range moqScenarios() {
		st := runMoQCell(subBin, serverAddr, s.sc)
		if s.name == "clean" {
			baseline = st.VideoFrames
		}
		emit(gradeMoQ(s.name, st, baseline))
	}

	return writeMoQMatrix(outDir, results)
}

// moqScenarios are MoQ-appropriate impairment profiles: loss/delay on the media
// DOWNLINK only (server->subscriber, the S2C direction), leaving the ACK uplink
// clean — a realistic lossy-downlink, and the condition under which QUIC's
// reliable-stream recovery is actually meant to work (impairing the ACK path too
// starves recovery and is not how video delivery degrades). A gradient from
// clean to heavy shows where glass-to-glass holds, degrades, then collapses.
func moqScenarios() []struct {
	name string
	sc   iscn.Scenario
} {
	delay := func(base, jit float64) iscn.Stage {
		d := &iscn.DelayParams{BaseMs: base}
		if jit > 0 {
			d.JitterMs, d.Distribution = jit, "uniform"
		}
		return iscn.Stage{Delay: d}
	}
	return []struct {
		name string
		sc   iscn.Scenario
	}{
		{"clean", iscn.Scenario{Name: "clean", Seed: 1, Pipeline: []iscn.Stage{delay(1, 0)}}},
		{"downlink-1pct", iscn.Scenario{Name: "downlink-1pct", Seed: 1,
			S2C: []iscn.Stage{{Loss: &iscn.LossParams{P: 0.01}}, delay(20, 0)}}},
		{"downlink-burst", iscn.Scenario{Name: "downlink-burst", Seed: 1,
			S2C: []iscn.Stage{{GE: &iscn.GEParams{P: 0.02, R: 0.5}}, delay(20, 5)}}},
		{"downlink-5pct", iscn.Scenario{Name: "downlink-5pct", Seed: 1,
			S2C: []iscn.Stage{{Loss: &iscn.LossParams{P: 0.05}}, delay(40, 10)}}},
	}
}

// runMoQCell pulls the stream through a relay impairing the QUIC path with sc,
// and returns the subscriber's glass-to-glass reception stats.
func runMoQCell(subBin, serverAddr string, sc iscn.Scenario) moqStats {
	eng, err := iscn.Build(sc)
	if err != nil {
		return moqStats{err: "build: " + err.Error()}
	}
	// A single-port UDP relay carries the one QUIC connection (sub<->server);
	// reuse the SRT relay (impair/relay) which learns the sender and impairs both
	// directions. The media flows server->sub, so loss there is what bites.
	rl, err := irelay.New(eng, serverAddr, nil)
	if err != nil {
		return moqStats{err: "relay: " + err.Error()}
	}
	defer rl.Close()

	out, err := exec.Command(subBin, "-addr", rl.Addr(), "-stream", "file", "-dur", moqDur).Output()
	if err != nil {
		return moqStats{err: "moq-sub: " + err.Error(), relayDropped: rl.Stats().Dropped}
	}
	var st moqStats
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		return moqStats{err: "parse: " + jerr.Error()}
	}
	st.relayDropped = rl.Stats().Dropped
	return st
}

// gradeMoQ turns the subscriber's reception into a glass-to-glass QoE verdict,
// graded relative to the clean baseline (the media plane is opaque, so there is
// no wire oracle — only "did the picture survive").
func gradeMoQ(name string, st moqStats, baselineFrames int) ires.Result {
	res := ires.Result{Lib: "prism-moq", Scenario: name}
	if st.err != "" {
		res.Err = st.err
		return res
	}
	bitrate := 0.0
	if st.ElapsedSec > 0 {
		bitrate = float64(st.Bytes) * 8 / 1e6 / st.ElapsedSec
	}
	deliveredPct := 100.0
	if baselineFrames > 0 {
		deliveredPct = 100 * float64(st.VideoFrames) / float64(baselineFrames)
	}
	res.Metrics = map[string]float64{
		// draft-evens-moq-bench-aligned vocabulary.
		"objectsDelivered": float64(st.VideoFrames),
		"groupsDelivered":  float64(st.Groups),
		"keyframes":        float64(st.KeyFrames),
		"bitrateMbps":      round2(bitrate),
		"firstKeyframeMs":  round2(st.FirstKeyframeMs),
		"relayDropped":     float64(st.relayDropped),
		"deliveredPct":     round2(deliveredPct),
	}
	res.Checks = []ires.Check{
		moqMediaFlowed(st),
		moqKeyframeDelivery(st),
		moqDeliveryHealth(name, st, baselineFrames, deliveredPct),
	}
	return res
}

func moqMediaFlowed(st moqStats) ires.Check {
	c := ires.Check{Name: "media-flowed"}
	if st.VideoFrames > 0 {
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("%d video object(s) delivered glass-to-glass", st.VideoFrames)
	} else {
		c.Verdict = ires.Fail
		c.Detail = "no media survived the impaired QUIC path"
	}
	return c
}

func moqKeyframeDelivery(st moqStats) ires.Check {
	c := ires.Check{Name: "keyframe-delivery"}
	switch {
	case st.KeyFrames > 0:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("%d keyframe group(s) delivered (decodable; late-joiners can start), first at %.0f ms", st.KeyFrames, st.FirstKeyframeMs)
	case st.VideoFrames > 0:
		c.Verdict = ires.Warn
		c.Detail = "frames delivered but no keyframe arrived (not independently decodable)"
	default:
		c.Verdict = ires.Fail
		c.Detail = "no keyframe delivered"
	}
	return c
}

// moqDeliveryHealth grades the glass-to-glass throughput against the clean
// baseline. MoQ objects ride reliable QUIC streams, so moderate loss is recovered
// (delivery holds, latency rises); severe loss stalls streams and collapses it.
func moqDeliveryHealth(name string, st moqStats, baselineFrames int, deliveredPct float64) ires.Check {
	c := ires.Check{Name: "glass-to-glass-delivery"}
	if name == "clean" || baselineFrames == 0 {
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("baseline: %d objects, %d keyframes, %.1f Mbps", st.VideoFrames, st.KeyFrames, metricBitrate(st))
		return c
	}
	switch {
	case deliveredPct >= 60:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("QUIC recovery held: %.0f%% of baseline objects delivered (%d, %.1f Mbps) under %d downlink drops, %.0f ms startup",
			deliveredPct, st.VideoFrames, metricBitrate(st), st.relayDropped, st.FirstKeyframeMs)
	case deliveredPct >= 20:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("degraded but survived: %.0f%% of baseline objects (%d, %.1f Mbps) under %d downlink drops — recovery + %.0f ms startup ate the live budget",
			deliveredPct, st.VideoFrames, metricBitrate(st), st.relayDropped, st.FirstKeyframeMs)
	default:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("glass-to-glass collapsed: only %.0f%% of baseline objects (%d) under %d downlink drops, %.0f ms startup (handshake stalled by downlink loss)",
			deliveredPct, st.VideoFrames, st.relayDropped, st.FirstKeyframeMs)
	}
	return c
}

func metricBitrate(st moqStats) float64 {
	if st.ElapsedSec <= 0 {
		return 0
	}
	return round2(float64(st.Bytes) * 8 / 1e6 / st.ElapsedSec)
}

func writeMoQMatrix(outDir string, results []ires.Result) error {
	m := ires.NewMatrix("Impair/Transit-WPT — MoQ glass-to-glass (Prism)", time.Now().UTC().Format(time.RFC3339), results)
	htmlPath := filepath.Join(outDir, "matrix.html")
	jsonPath := filepath.Join(outDir, "matrix.json")
	if err := writeFile(htmlPath, func(f *os.File) error { return ireport.WriteHTML(f, m) }); err != nil {
		return err
	}
	if err := writeFile(jsonPath, func(f *os.File) error { return ireport.WriteJSON(f, m) }); err != nil {
		return err
	}
	fmt.Printf("\nmatrix: %s  (and %s)\n", htmlPath, jsonPath)
	return nil
}

// goBuild compiles a Prism command to a temp binary and returns its path.
func goBuild(dir, name, pkg string) (string, error) {
	out := filepath.Join(os.TempDir(), "tw-"+name)
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build %s: %w: %s", name, err, b)
	}
	return out, nil
}
