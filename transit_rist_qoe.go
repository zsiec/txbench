package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iristrelay "github.com/zsiec/impair/ristrelay"
	iscn "github.com/zsiec/impair/scenario"
	"github.com/zsiec/ristgo"
)

// runRistQoE is the RIST glass-to-glass QoE vertical — the one P3 deferred for
// lack of a Prism RIST ingest. We give Prism that ingest (moq-server's stdin
// mode) and impair the RIST CONTRIBUTION link: a RIST sender pushes the bundled
// MPEG-TS THROUGH the impair relay to a RIST receiver, whose ARQ-recovered output
// is piped into Prism's demux -> MoQ pipeline, and a headless subscriber grades
// the glass-to-glass QoE on the (clean) MoQ leg. So the verdict answers: does
// RIST's ARQ protect a lossy contribution link well enough to deliver clean media
// to the player? (This stresses the INGEST link — complementary to the Prism MoQ
// row, which stresses the MoQ downlink.)
func runRistQoE(outDir string) error {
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

	scns := []struct {
		name string
		sc   iscn.Scenario
	}{
		{"rist-ingest-clean", iscn.Scenario{Name: "clean", Seed: 1, Pipeline: []iscn.Stage{{Delay: &iscn.DelayParams{BaseMs: 1}}}}},
		// Lossy contribution link: RIST ARQ must recover it so the player still
		// gets clean media (RIST is built for exactly this — the contribution link).
		{"rist-ingest-lossy", iscn.Scenario{Name: "lossy", Seed: 1,
			Pipeline: []iscn.Stage{{Loss: &iscn.LossParams{P: 0.01}}, {Delay: &iscn.DelayParams{BaseMs: 20}}}}},
		{"rist-ingest-burst", iscn.Scenario{Name: "burst", Seed: 1,
			Pipeline: []iscn.Stage{{GE: &iscn.GEParams{P: 0.02, R: 0.5}}, {Delay: &iscn.DelayParams{BaseMs: 20}}}}},
	}

	var results []ires.Result
	var baseline moqStats
	for i, s := range scns {
		st := runRistQoeCell(srvBin, subBin, ts, s.sc)
		if i == 0 {
			baseline = st
		}
		r := gradeMoQ(s.name, st, baseline)
		r.Lib = "ristgo-prism" // RIST contribution -> Prism MoQ
		results = append(results, r)
		fmt.Printf("%-12s %-18s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}

	m := ires.NewMatrix("Impair/Transit-WPT — RIST glass-to-glass (contribution → Prism MoQ)", time.Now().UTC().Format(time.RFC3339), results)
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

// runRistQoeCell wires one isolated chain: RIST sender -> impair relay -> RIST
// receiver -> moq-server stdin (demux -> MoQ) -> moq-sub, and returns the
// subscriber's glass-to-glass reception.
func runRistQoeCell(srvBin, subBin, ts string, sc iscn.Scenario) moqStats {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	moqPort, err := freeUDPPort()
	if err != nil {
		return moqStats{err: "port: " + err.Error()}
	}
	moqAddr := fmt.Sprintf("127.0.0.1:%d", moqPort)
	ristPort, err := freeEvenPort()
	if err != nil {
		return moqStats{err: "port: " + err.Error()}
	}
	ristAddr := fmt.Sprintf("127.0.0.1:%d", ristPort)

	// moq-server ingesting MPEG-TS from stdin, serving MoQ on moqAddr.
	srv := exec.Command(srvBin, "-addr", moqAddr, "-stream", "file", "-")
	stdin, err := srv.StdinPipe()
	if err != nil {
		return moqStats{err: "stdin: " + err.Error()}
	}
	if err := srv.Start(); err != nil {
		return moqStats{err: "moq-server: " + err.Error()}
	}
	defer killProc(srv)
	if !waitUDPBound(moqPort, 8*time.Second) {
		return moqStats{err: "moq-server never bound MoQ"}
	}

	opts := []ristgo.Option{ristgo.WithProfile(ristgo.ProfileSimple), ristgo.WithBuffer(200 * time.Millisecond)}

	// RIST receiver: ARQ-recovered contribution; its TS output feeds Prism's stdin.
	recv, err := ristgo.Listen(ctx, ristAddr, opts...)
	if err != nil {
		return moqStats{err: "rist listen: " + err.Error()}
	}
	defer recv.Close()
	go func() { _, _ = io.Copy(stdin, recv); _ = stdin.Close() }()

	// Impair relay on the RIST contribution link.
	eng, err := iscn.Build(sc)
	if err != nil {
		return moqStats{err: "build: " + err.Error()}
	}
	rl, err := iristrelay.New(eng, ristAddr, nil)
	if err != nil {
		return moqStats{err: "relay: " + err.Error()}
	}
	defer rl.Close()

	// RIST sender: push the bundled TS through the relay, looped for continuity.
	send, err := ristgo.Dial(ctx, rl.RTPAddr(), opts...)
	if err != nil {
		return moqStats{err: "rist dial: " + err.Error()}
	}
	defer send.Close()
	go ristPushLoop(ctx, send, ts, moqRateBytesPerSec)

	// Let the RIST link establish + media flow into the demux (fill a GOP).
	time.Sleep(3 * time.Second)

	out, err := exec.Command(subBin, "-addr", moqAddr, "-stream", "file", "-dur", moqDur).Output()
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

const moqRateBytesPerSec = 8e6 / 8 // 8 Mbps, matching the file-ingest pacing

// ristPushLoop streams tsPath to w at bytesPerSec, looping until ctx is done.
func ristPushLoop(ctx context.Context, w io.Writer, tsPath string, bytesPerSec float64) {
	buf := make([]byte, 1316)
	for ctx.Err() == nil {
		f, err := os.Open(tsPath)
		if err != nil {
			return
		}
		start := time.Now()
		var sent float64
		for ctx.Err() == nil {
			n, rerr := f.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					f.Close()
					return
				}
				sent += float64(n)
				if d := time.Until(start.Add(time.Duration(sent / bytesPerSec * float64(time.Second)))); d > 0 {
					time.Sleep(d)
				}
			}
			if rerr != nil {
				break
			}
		}
		f.Close()
	}
}
