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
			"Real ristgo bonding over two independently-impaired links. The marquee invariant: a burst on one link is masked with zero gap by the redundant path — and the bond-failover row pushes it further, taking one link FULLY DARK for 0.8s mid-stream (a real path outage, 380 packets dropped) which the redundant path masks seamlessly, delivered 1200/1200, zero gap. The honest WARN is where the wire can't attribute a double-loss without exact ledgers."},
		{"testdata/fec/matrix.json", "SMPTE 2022-1 — forward error correction", T2,
			"Real ristgo column FEC through an ARQ-isolated relay (RTCP swallowed). Delivery and the implementation's FEC-recovered count are cross-checked against the matrix recoverability model — over-claiming is a FAIL."},
		{"testdata/ristmain/matrix.json", "RIST Main + Advanced — encrypted profiles", T2,
			"The two encrypted RIST profiles: MAIN (GRE + DTLS) and ADVANCED (GRE + native PSK-AES-256 + payload compression), real ristgo sender↔receiver through the generic single-port impair relay (Main/Advanced tunnel over one UDP port, so the profile-agnostic relay carries them; the RIST-Simple even/odd relay can't). Both media planes are OPAQUE, so per the encrypted-payload posture they're impaired payload-AGNOSTICALLY and graded on delivery + secure-session survival — a selective-drop cell would be refused (RequiresCleartext). The secure session survives a 1% + 20ms link and RIST ARQ recovers it (100% delivered under drops) for both profiles; the Advanced rows additionally exercise Advanced-only paths (Compression fails validation on Simple/Main). Cross-impl encrypted rows (libRIST↔ristgo) are a follow-on — ristrust's DTLS is codec-only."},
		{"testdata/tier1/matrix.json", "RIST Tier-1 — white-box (bit-deterministic)", T1,
			"IMPAIR's seeded engine decides the losses; ristgo's REAL flow core recovers them over a virtual clock — no sockets, no wall clock. Byte-identical run to run, golden-gated. The four RIST delivery invariants, asserted from ground truth."},
		{"testdata/moq/matrix.json", "MoQ — glass-to-glass (Prism, draft-15)", T2,
			"Real Prism MoQ media (SRT ingest → demux → MoQ-over-QUIC) pulled by a headless Go subscriber THROUGH the impair relay. Opaque media plane (encrypted QUIC), so the verdict is glass-to-glass QoE — did the picture survive, and stay in sync — from video+audio frames/keyframes + A/V skew vs a clean baseline, downlink loss only. QUIC's loss recovery rides out STEADY loss (≤1%) at full delivery; under BURSTY (Gilbert-Elliott) loss the picture collapses (~13% of frames) AND desyncs catastrophically (audio outlives the HOL-blocked video → 100s+ A/V skew) — the moat a pure delivery count misses. The ancillary-survival check adds the broadcast nuance: captions (own track) plus SCTE-35 ad-markers and SMPTE timecode (the metadata track) ride out the loss the video can't — the data survives, the picture doesn't. Delivered-% + skew carry bootstrap-CI bands. (Measured on the hardened relay, P0.f: self-overhead <3%, so the collapse is QUIC's, not the relay's.)"},
		{"testdata/moqrs/matrix.json", "MoQ — glass-to-glass (moq-rs / moq-lite)", T2,
			"A SECOND, independent MoQ implementation — kixelated/moq's Rust stack (moq-relay + moq-bench) — behind the same seeded relay, the way libRIST sits beside ristgo. A publisher feeds a local relay directly; a subscriber pulls the tracks back over a single QUIC/WebTransport connection THROUGH the impair relay, graded on group throughput retention vs its own clean baseline with bootstrap-CI bands. THE INTEROP AXIS, flagged on every row: moq-rs speaks moq-lite — a forwards-compatible SUBSET of IETF moq-transport, not Prism's draft-15 — so the two do NOT directly interoperate; each runs its own stack through the relay. Protocol/draft skew is a conformance dimension, not a bug. NOW A FAIR HEAD-TO-HEAD with the Prism row: on the hardened relay (P0.f) this stack runs at the same ~4 Mbps as Prism, and shows the same shape — moq-lite's QUIC recovery rides out steady loss (≤1%) at full delivery, then collapses under bursty GE loss (~5%), exactly where Prism's draft-15 also collapses. (The residual difference is the media model — synthetic groups vs Prism's real H.264 GOPs — inherent to two different stacks; each is still read against its own baseline.) downlink-severe (40% loss) is the negative control that MUST fail — proving the grader bites."},
		{"testdata/ristqoe/matrix.json", "RIST glass-to-glass — contribution → Prism MoQ", T2,
			"RIST QoE on the CONTRIBUTION link (the first mile RIST is built for) — complementary to the MoQ rows, which stress the downlink. A real ristgo sender pushes the bundled MPEG-TS THROUGH the impair relay to a ristgo receiver, whose ARQ-recovered output is piped into Prism's demux → MoQ pipeline (moq-server's new stdin ingest), and the headless subscriber grades glass-to-glass QoE on the clean MoQ leg. The verdict: does RIST's ARQ protect a lossy contribution link well enough to deliver clean media to the player? It does — with 117 packets dropped on a 1% link and 488 on a bursty GE link, the player still gets 97% of frames, all keyframes, in A/V sync. The pointed contrast: the SAME GE burst collapses MoQ-over-QUIC to ~13% (HOL-blocking, no recovery in the live window) while RIST ARQ + a 200ms buffer holds at 97% — different transport, different link, different resilience."},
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
		sec := ireport.DashboardSection{Title: sp.title, Tier: sp.tier, Blurb: sp.blurb, Matrix: m}
		// optional per-cell "what survived" filmstrip sidecar (bake with -moqframes)
		if fr, err := os.ReadFile(filepath.Join(filepath.Dir(sp.path), "frames.json")); err == nil {
			sec.Frames = fr
		}
		sections = append(sections, sec)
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
