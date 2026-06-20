package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
)

// runDashboard aggregates the per-capability matrix artifacts into one
// self-contained "Signal Bench" conformance dashboard. It reads the committed
// matrix.json files (regenerate them first with -transit/-rist/-bond/-fec/
// -rist-tier1) and renders them as cross-protocol sections with tier badges,
// drill-down, and methodology framing.
func runDashboard(outDir string) error {
	const T1 = "Tier-1 bit-deterministic"
	const T2 = "Tier-2 distribution-reproducible"
	specs := []struct{ path, title, tier, blurb string }{
		{"testdata/transit/matrix.json", "SRT conformance", T2,
			"Live SRT under deterministic impairment — handshake, delivery integrity, NAK-driven ARQ, and ACK health, judged from the wire. Includes a broken-ctl negative control that MUST fail, proving the oracle bites."},
		{"testdata/rist/matrix.json", "RIST Simple — cross-implementation", T2,
			"RIST Simple Profile across three independent stacks — ristgo (Go), libRIST (C), ristrust (Rust) — the foreign two as opaque subprocess SUTs graded wire-only; ARQ confirmed from observed retransmits, not self-report."},
		{"testdata/bond/matrix.json", "SMPTE 2022-7 — seamless bonding", T2,
			"Real ristgo bonding over two independently-impaired links. The marquee invariant: a burst on one link is masked with zero gap by the redundant path. The honest WARN is where the wire can't attribute a double-loss without exact ledgers."},
		{"testdata/fec/matrix.json", "SMPTE 2022-1 — forward error correction", T2,
			"Real ristgo column FEC through an ARQ-isolated relay (RTCP swallowed). Delivery and the implementation's FEC-recovered count are cross-checked against the matrix recoverability model — over-claiming is a FAIL."},
		{"testdata/tier1/matrix.json", "RIST Tier-1 — white-box (bit-deterministic)", T1,
			"IMPAIR's seeded engine decides the losses; ristgo's REAL flow core recovers them over a virtual clock — no sockets, no wall clock. Byte-identical run to run, golden-gated. The four RIST delivery invariants, asserted from ground truth."},
		{"testdata/moq/matrix.json", "MoQ — glass-to-glass (Prism, draft-15)", T2,
			"Real Prism MoQ media (SRT ingest → demux → MoQ-over-QUIC) pulled by a headless Go subscriber THROUGH the impair relay. The media plane is opaque (encrypted QUIC), so the verdict is glass-to-glass QoE — did the picture survive, and stay in sync — from video+audio frames/keyframes delivered and A/V skew vs a clean baseline, downlink loss only. The moat: under loss, audio survives while video HOL-blocks, so the picture breaks AND desyncs (a failure pure delivery counts miss). The ancillary-survival check adds the broadcast nuance — captions (own MoQ track), SCTE-35 ad-markers and SMPTE timecode (the metadata track) ride out the loss (90–98% of captions, markers intact) while the high-bitrate video collapses to 13–24%: the data survives, the picture doesn't. Delivered-% carries bootstrap-CI bands over repeated runs. The same seeded relay now grades SRT, RIST, and MoQ."},
		{"testdata/moqrs/matrix.json", "MoQ — glass-to-glass (moq-rs / moq-lite)", T2,
			"A SECOND, independent MoQ implementation — kixelated/moq's Rust stack (moq-relay + moq-bench) — behind the same seeded relay, the way libRIST sits beside ristgo. A publisher feeds a local relay directly; a subscriber pulls the tracks back over a single QUIC/WebTransport connection THROUGH the impair relay, graded on group throughput retention vs its own clean baseline with bootstrap-CI bands. THE INTEROP AXIS, flagged on every row: moq-rs speaks moq-lite — a forwards-compatible SUBSET of IETF moq-transport, not Prism's draft-15 — so the two do NOT directly interoperate; each runs its own stack through the relay. Protocol/draft skew is a conformance dimension, not a bug. CAVEAT — NOT a head-to-head with the Prism row: this stack runs at a deliberately low ~0.3 Mbps to stay under the naive relay's throughput ceiling (P0.f), where moq-lite's QUIC recovery repairs all four published downlink profiles; Prism carries ~4 Mbps real video. Read each row against its OWN baseline. downlink-severe (40% loss) is the negative control that MUST fail — proving the grader bites."},
	}

	var sections []ireport.DashboardSection
	loaded := 0
	for _, sp := range specs {
		f, err := os.Open(sp.path)
		if err != nil {
			fmt.Printf("  skip %-34s (not found — run its matrix first)\n", sp.path)
			continue
		}
		var m ires.Matrix
		dec := json.NewDecoder(f)
		derr := dec.Decode(&m)
		f.Close()
		if derr != nil {
			return fmt.Errorf("%s: %w", sp.path, derr)
		}
		sections = append(sections, ireport.DashboardSection{Title: sp.title, Tier: sp.tier, Blurb: sp.blurb, Matrix: m})
		loaded++
	}
	if loaded == 0 {
		return fmt.Errorf("no matrix.json artifacts found under testdata/ — run -transit/-rist/-bond/-fec/-rist-tier1 first")
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	out := filepath.Join(outDir, "dashboard.html")
	if err := writeFile(out, func(f *os.File) error {
		return ireport.WriteDashboard(f, "Transit-WPT Signal Bench", time.Now().UTC().Format(time.RFC3339), sections)
	}); err != nil {
		return err
	}
	fmt.Printf("\ndashboard (%d matrices): %s\n", loaded, out)
	return nil
}
