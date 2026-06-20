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
	istat "github.com/zsiec/impair/stat"
)

// moqStats mirrors prism/moqclient.Stats (the moq-sub JSON output).
type moqStats struct {
	VideoFrames     int     `json:"videoFrames"`
	KeyFrames       int     `json:"keyFrames"`
	Groups          int     `json:"groups"`
	VideoBytes      int64   `json:"videoBytes"`
	AudioFrames     int     `json:"audioFrames"`
	AudioBytes      int64   `json:"audioBytes"`
	Bytes           int64   `json:"bytes"`
	FirstFrameMs    float64 `json:"firstFrameMs"`
	FirstKeyframeMs float64 `json:"firstKeyframeMs"`
	AVSkewMs        float64 `json:"avSkewMs"`
	AVValid         bool    `json:"avValid"`
	ElapsedSec      float64 `json:"elapsedSec"`
	// Ancillary-signal survival (P4.5): captions (own MoQ track), SCTE-35 +
	// timecode (via the periodic "stats" metadata track).
	CaptionFrames  int    `json:"captionFrames"`
	StatsSnapshots int    `json:"statsSnapshots"`
	SCTE35Events   int    `json:"scte35Events"`
	CaptionTotal   int    `json:"captionTotal"`
	Timecode       string `json:"timecode"`
	relayDropped   uint64
	err            string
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
	var baseline moqStats
	emit := func(r ires.Result) {
		results = append(results, r)
		fmt.Printf("%-10s %-16s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	// Glass-to-glass QoE is distribution-reproducible (real QUIC on a real socket),
	// so each scenario runs moqReps times: the worst-verdict rep surfaces (any
	// transient FAIL is never hidden) and the per-rep video-delivery samples are
	// reduced to a bootstrap CI band (mirrors the SRT Tier-2 discipline).
	for si, s := range moqScenarios() {
		reps := make([]moqStats, 0, moqReps)
		for i := 0; i < moqReps; i++ {
			reps = append(reps, runMoQCell(subBin, serverAddr, s.sc))
		}
		if si == 0 {
			baseline = reps[0]
		}
		worst := gradeMoQ(s.name, reps[0], baseline)
		var samples []float64
		for _, st := range reps {
			if st.err == "" && baseline.VideoFrames > 0 {
				samples = append(samples, 100*float64(st.VideoFrames)/float64(baseline.VideoFrames))
			}
		}
		for _, st := range reps[1:] {
			if r := gradeMoQ(s.name, st, baseline); r.Verdict() > worst.Verdict() {
				worst = r
			}
		}
		if len(samples) >= 2 && worst.Metrics != nil {
			ci := istat.BootstrapMeanCI(samples, 0.025, 2000, 1)
			worst.Metrics["deliveredPctMean"] = round2(ci.Mean)
			worst.Metrics["deliveredPctLo"] = round2(ci.Lo)
			worst.Metrics["deliveredPctHi"] = round2(ci.Hi)
			worst.Metrics["reps"] = float64(len(reps))
		}
		emit(worst)
	}

	return writeMoQMatrix(outDir, results)
}

// moqReps is the per-scenario repetition count for the bootstrap-CI band.
const moqReps = 2

// moqScenarios are the named, provenanced MoQ bench profiles (the published MoQ
// rows). All impair the media DOWNLINK only (server->subscriber, the S2C
// direction), leaving the QUIC ACK uplink clean — a realistic lossy-downlink, and
// the condition QUIC's reliable-stream recovery is meant for (impairing the ACK
// path too starves recovery and is not how video delivery degrades). A gradient
// from clean to bursty shows where glass-to-glass holds, then desyncs:
//
//	clean          synthetic        1 ms, no loss — the QoE baseline.
//	downlink-mild  synthetic        0.2% IID loss + 10 ms — light residual loss.
//	downlink-1pct  synthetic        1% IID loss + 20 ms — steady congested loss.
//	downlink-burst Gilbert-Elliott  P=.02/R=.5 (~3.8% bursty) + 20 ms ± 5 — a
//	                                 wireless/mobile-handover burst (the GE model,
//	                                 netem gemodel vocabulary) — the QoE knee.
//
// QUIC recovery rides out the STEADY profiles (mild, 1pct) at full delivery; the
// BURSTY profile is the knee where the picture collapses and desyncs.
//
// The relay datapath is now hardened (PLAN P0.f: timer-heap egress + pooled
// buffers, gated self-overhead <3% of injected delay), so the collapse is the
// QUIC HOL-blocking under loss+delay, not relay overhead. (These committed
// artifacts were generated before the hardening; a refresh is a tracked
// follow-on.) The A/V-sync *mechanism* is sound regardless.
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
		// STEADY loss (IID): QUIC recovery rides it out — video holds at full
		// delivery, A/V stays in sync (measured on the hardened relay).
		{"downlink-mild", iscn.Scenario{Name: "downlink-mild", Seed: 1,
			S2C: []iscn.Stage{{Loss: &iscn.LossParams{P: 0.002}}, delay(10, 0)}}},
		{"downlink-1pct", iscn.Scenario{Name: "downlink-1pct", Seed: 1,
			S2C: []iscn.Stage{{Loss: &iscn.LossParams{P: 0.01}}, delay(20, 0)}}},
		// BURSTY loss (Gilbert-Elliott): long loss runs exceed QUIC's recovery
		// window, so high-bitrate video collapses (HOL blocking in reliable streams)
		// while low-bitrate audio survives — catastrophic A/V desync. This is the
		// knee, not 1% IID; steady loss is recovered, bursts are not.
		{"downlink-burst", iscn.Scenario{Name: "downlink-burst", Seed: 1,
			S2C: []iscn.Stage{{GE: &iscn.GEParams{P: 0.02, R: 0.5}}, delay(20, 5)}}},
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
// no wire oracle — only "did the picture survive, with audio, in sync").
func gradeMoQ(name string, st moqStats, base moqStats) ires.Result {
	res := ires.Result{Lib: "prism-moq", Scenario: name}
	if st.err != "" {
		res.Err = st.err
		return res
	}
	bitrate := 0.0
	if st.ElapsedSec > 0 {
		bitrate = float64(st.Bytes) * 8 / 1e6 / st.ElapsedSec
	}
	pct := func(got, baseline int) float64 {
		if baseline <= 0 {
			return 100
		}
		return 100 * float64(got) / float64(baseline)
	}
	deliveredPct := pct(st.VideoFrames, base.VideoFrames)
	audioPct := pct(st.AudioFrames, base.AudioFrames)
	skewDrift := st.AVSkewMs - base.AVSkewMs
	if skewDrift < 0 {
		skewDrift = -skewDrift
	}
	res.Metrics = map[string]float64{
		// draft-evens-moq-bench-aligned vocabulary.
		"objectsDelivered":  float64(st.VideoFrames),
		"groupsDelivered":   float64(st.Groups),
		"keyframes":         float64(st.KeyFrames),
		"audioObjects":      float64(st.AudioFrames),
		"bitrateMbps":       round2(bitrate),
		"firstKeyframeMs":   round2(st.FirstKeyframeMs),
		"avSkewMs":          round2(st.AVSkewMs),
		"avSkewDriftMs":     round2(skewDrift),
		"relayDropped":      float64(st.relayDropped),
		"deliveredPct":      round2(deliveredPct),
		"audioDeliveredPct": round2(audioPct),
		// ancillary-signal survival
		"captionFrames":  float64(st.CaptionFrames),
		"scte35Events":   float64(st.SCTE35Events),
		"statsSnapshots": float64(st.StatsSnapshots),
	}
	res.Checks = []ires.Check{
		moqMediaFlowed(st),
		moqKeyframeDelivery(st),
		moqDeliveryHealth(name, st, base.VideoFrames, deliveredPct),
		moqAudioDelivery(name, st, audioPct),
		moqAVSync(name, st, skewDrift),
		moqAncillary(name, st, base),
	}
	return res
}

// moqAncillary grades broadcast ancillary-signal survival: closed captions ride
// their own MoQ track (frame-level, vs the clean baseline), while SCTE-35
// ad-markers and SMPTE timecode ride the periodic "stats" metadata track — so
// this answers "did the captions and ad-markers survive the impaired link?", a
// revenue-critical broadcast concern pure A/V delivery misses.
func moqAncillary(name string, st, base moqStats) ires.Check {
	c := ires.Check{Name: "ancillary-survival"}
	scte := ""
	if st.SCTE35Events > 0 {
		scte = fmt.Sprintf(", %d SCTE-35 marker(s)", st.SCTE35Events)
	}
	tc := ""
	if st.Timecode != "" {
		tc = ", timecode " + st.Timecode
	}
	if base.CaptionFrames == 0 {
		// No captions in the source: report whatever metadata flowed, never fail.
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("no captions in source; %d metadata snapshot(s)%s%s", st.StatsSnapshots, scte, tc)
		return c
	}
	capPct := 100 * float64(st.CaptionFrames) / float64(base.CaptionFrames)
	meta := st.StatsSnapshots > 0
	switch {
	case name == "clean":
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("baseline: %d caption frames, %d metadata snapshot(s)%s%s", st.CaptionFrames, st.StatsSnapshots, scte, tc)
	case capPct >= 60 && meta:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("ancillary held: %.0f%% of caption frames (%d), metadata channel up%s%s", capPct, st.CaptionFrames, scte, tc)
	case capPct >= 20 || meta:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("ancillary degraded: %.0f%% of caption frames (%d), %d metadata snapshot(s)%s", capPct, st.CaptionFrames, st.StatsSnapshots, scte)
	default:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("ancillary lost: %.0f%% of caption frames (%d), metadata channel silent — captions/ad-markers gone", capPct, st.CaptionFrames)
	}
	return c
}

// moqAudioDelivery: did the audio track survive glass-to-glass alongside video?
func moqAudioDelivery(name string, st moqStats, audioPct float64) ires.Check {
	c := ires.Check{Name: "audio-delivery"}
	switch {
	case st.AudioFrames == 0:
		c.Verdict = ires.Warn
		c.Detail = "no audio delivered (track absent, or audio fully stalled)"
	case name == "clean":
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("baseline: %d audio object(s) delivered", st.AudioFrames)
	case audioPct >= 60:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("audio held: %.0f%% of baseline objects (%d)", audioPct, st.AudioFrames)
	default:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("audio degraded: %.0f%% of baseline objects (%d)", audioPct, st.AudioFrames)
	}
	return c
}

// moqAVSync: did audio and video stay in step? The skew drift from the clean
// baseline grows when one track stalls relative to the other.
func moqAVSync(name string, st moqStats, skewDrift float64) ires.Check {
	c := ires.Check{Name: "av-sync"}
	if !st.AVValid {
		c.Verdict = ires.Pass
		c.Detail = "n/a (single track — A/V sync not applicable)"
		return c
	}
	switch {
	case name == "clean":
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("baseline A/V skew %.0f ms", st.AVSkewMs)
	case skewDrift <= 400:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("in sync: A/V skew %.0f ms (drift %.0f ms from baseline)", st.AVSkewMs, skewDrift)
	case skewDrift <= 1500:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("drifting: A/V skew %.0f ms (%.0f ms from baseline) — one track lagging", st.AVSkewMs, skewDrift)
	default:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("desynced: A/V skew %.0f ms (%.0f ms from baseline)", st.AVSkewMs, skewDrift)
	}
	return c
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
