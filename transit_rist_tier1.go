package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	iengine "github.com/zsiec/impair/engine"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iscn "github.com/zsiec/impair/scenario"
	rconf "github.com/zsiec/ristgo/conformance"
)

const tier1Packets = 200

// runRistTier1 is the P2.2 bit-deterministic Tier-1 RIST vertical: IMPAIR's
// seeded engine decides the losses, and ristgo's REAL flow core — driven Sans-I/O
// over a virtual clock via ristgo/conformance (no sockets, no wall clock, no
// goroutines) — must recover them. We grade the four RIST delivery invariants and
// the ARQ recovery from ground truth. This is the white-box counterpart to the
// Tier-2 socket matrices: the impairment engine owns the loss, the transport core
// owns the recovery, and the whole run is byte-identical on any machine.
// tier1Cells runs the bit-deterministic Tier-1 scenarios and returns the graded
// results. Factored out so a golden test can pin the verdicts without writing
// files — the run has no I/O and no wall clock, so it is byte-identical run to run.
func tier1Cells() []ires.Result {
	burst := iscn.Examples()["lossy-burst"] // IMPAIR Gilbert-Elliott bursty loss
	geDrops := impairDropSet(burst, tier1Packets)

	scns := []struct {
		name        string
		drop        rconf.DropFunc
		recoverable bool
		contiguous  bool
	}{
		{"tier1-clean", nil, true, true},
		// IMPAIR's GE burst, originals dropped only -> ARQ must recover every one.
		{"tier1-ge-recoverable", func(seq uint32, firstTx bool) bool { return firstTx && geDrops[seq] }, true, true},
		// The SAME GE droplist, originals AND retransmits dropped -> unrecoverable;
		// the core must degrade gracefully (in order, no dups) and account the loss.
		{"tier1-ge-unrecoverable", func(seq uint32, firstTx bool) bool { return geDrops[seq] }, false, false},
	}

	var results []ires.Result
	for _, s := range scns {
		r := rconf.Run(rconf.Options{Packets: tier1Packets, RequireContiguous: s.contiguous}, s.drop)
		injected := 0
		if s.drop != nil {
			injected = len(geDrops)
		}
		results = append(results, gradeTier1(s.name, r, s.recoverable, injected))
	}
	return results
}

func runRistTier1(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	results := tier1Cells()
	for _, r := range results {
		fmt.Printf("%-12s %-22s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}

	m := ires.NewMatrix("Impair/Transit-WPT — RIST Tier-1 (bit-deterministic)", time.Now().UTC().Format(time.RFC3339), results)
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

// impairDropSet drives n media packets through the IMPAIR engine for sc and
// returns the set of RTP sequence numbers (0-based, = media index) it dropped —
// the realized droplist that the Tier-1 conformance run replays against the RIST
// core.
func impairDropSet(sc iscn.Scenario, n int) map[uint32]bool {
	eng, err := iscn.Build(sc)
	if err != nil {
		return nil
	}
	drops := map[uint32]bool{}
	for k := 0; k < n; k++ {
		for _, a := range eng.Handle(iengine.Packet{Data: []byte{byte(k), byte(k >> 8)}, Dir: iengine.C2S}, int64(k)) {
			if a.Kind == iengine.Drop {
				drops[uint32(int(a.Seq)-1)] = true // ingress Seq is 1-based; RTP seq is 0-based
			}
		}
	}
	return drops
}

// gradeTier1 turns a deterministic conformance.Result into the Tier-1 RIST
// verdict: the protocol invariants, the ARQ recovery, and delivery accounting.
func gradeTier1(name string, r rconf.Result, recoverable bool, injected int) ires.Result {
	res := ires.Result{Lib: "ristgo-core", Scenario: name}
	res.Metrics = map[string]float64{
		"sent":         float64(r.Sent),
		"delivered":    float64(r.Delivered),
		"injectedLoss": float64(injected),
		"fwdDropped":   float64(r.ForwardDropped),
		"recovered":    float64(r.Recovered),
		"lost":         float64(r.Lost),
		"invariants":   float64(len(r.Invariants)),
	}
	res.Checks = []ires.Check{
		tier1Invariants(r),
		tier1Recovery(r, recoverable),
		tier1Delivery(r, recoverable),
	}
	return res
}

// 1. invariants-hold: the load-bearing white-box check — no duplicate delivery,
// in-order, nothing past the playout deadline. A violation is a protocol FAIL.
func tier1Invariants(r rconf.Result) ires.Check {
	c := ires.Check{Name: "invariants-hold"}
	if len(r.Invariants) == 0 {
		c.Verdict = ires.Pass
		c.Detail = "no-duplicate, in-order, within-deadline all hold"
	} else {
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("RIST invariant violation(s): %v", r.Invariants)
	}
	return c
}

// 2. arq-recovery: under recoverable loss the core MUST recover every packet
// (nothing lost); under unrecoverable loss it degrades gracefully (loss accounted,
// order preserved — judged by invariants-hold, so here it is a PASS note).
func tier1Recovery(r rconf.Result, recoverable bool) ires.Check {
	c := ires.Check{Name: "arq-recovery"}
	switch {
	case r.ForwardDropped == 0:
		c.Verdict = ires.Pass
		c.Detail = "no loss injected (ARQ not exercised)"
	case recoverable && r.Lost == 0:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("ARQ recovered all loss: %d packet(s) recovered, 0 lost", r.Recovered)
	case recoverable:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("recoverable loss NOT recovered: %d lost despite a return channel", r.Lost)
	default:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("graceful degradation: %d unrecoverable loss(es) abandoned, %d recovered, order preserved", r.Lost, r.Recovered)
	}
	return c
}

// 3. delivery-accounting: delivered + lost must reconcile with sent.
func tier1Delivery(r rconf.Result, recoverable bool) ires.Check {
	c := ires.Check{Name: "delivery-accounting"}
	switch {
	case recoverable && r.Delivered == r.Sent:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("delivered %d/%d", r.Delivered, r.Sent)
	case recoverable:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("incomplete under recoverable loss: delivered %d/%d", r.Delivered, r.Sent)
	case r.Delivered+int(r.Lost) == r.Sent:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("delivered %d/%d, %d unrecoverable (accounted)", r.Delivered, r.Sent, r.Lost)
	default:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("accounting gap: delivered %d + lost %d != sent %d", r.Delivered, r.Lost, r.Sent)
	}
	return c
}
