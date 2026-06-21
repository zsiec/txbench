package main

import (
	"fmt"
	"time"
)

// geCond is one Gilbert-Elliott channel setting: a target mean loss reached at a
// target mean burst length. We carry both the human-readable targets and the
// derived GE parameters so the sweep can label rows by intent and the relay can be
// configured directly.
type geCond struct {
	meanLoss  float64 // target marginal loss fraction
	meanBurst float64 // target mean burst length in packets (1/geR)
	badLoss   float64 // per-packet loss probability in the BAD state
	p         float64 // good→bad transition probability
	rr        float64 // bad→good transition probability (mean burst = 1/rr)
}

// geParams derives Gilbert-Elliott transition probabilities that hit a target mean
// loss at a target mean burst length, with the GOOD state lossless (geGoodLoss=0).
//
// With geGoodLoss=0 the marginal loss is badFraction*badLoss where
// badFraction = p/(p+r). Fix the BAD-state loss probability at badLoss; then the
// required bad fraction is meanLoss/badLoss. Mean burst length L=1/r fixes r=1/L,
// and badFraction = p/(p+r) ⇒ p = r*badFraction/(1-badFraction). Picking a high
// badLoss keeps the bad fraction (and so p) small, so the channel spends most time
// in GOOD and loss arrives in concentrated runs of mean length L.
func geParams(meanLoss, meanBurst, badLoss float64) (p, r float64) {
	r = 1.0 / meanBurst
	bf := meanLoss / badLoss // steady-state fraction of time in BAD
	if bf >= 1 {
		bf = 0.999
	}
	p = r * bf / (1 - bf)
	return p, r
}

func newGECond(meanLoss, meanBurst, badLoss float64) geCond {
	p, r := geParams(meanLoss, meanBurst, badLoss)
	return geCond{meanLoss: meanLoss, meanBurst: meanBurst, badLoss: badLoss, p: p, rr: r}
}

// runGilbertElliott runs the bursty-loss survivability sweep. At a FIXED mean loss
// it lengthens the loss bursts (mean burst 2 → 5 → 10 packets) and shows whether
// delivery degrades — the regime an i.i.d.-sized FEC controller silently
// under-protects, because a code dimensioned for the average loss cannot span a
// run of consecutive erasures longer than its repair budget.
//
// It mirrors runSurvive: a fixed live workload at an equal latency budget, two RTT
// regimes, every transport. The extra 'loss/burst' column reports the marginal loss
// and mean burst length the relay actually realized, so the table is self-checking.
func runGilbertElliott(reps int) {
	transports := []transport{gosrtTransport{}, srtgoTransport{}, ristgoTransport{}, loomTransport{}, loomTransport{sliding: true}}
	delays := []time.Duration{20 * time.Millisecond, 300 * time.Millisecond} // one-way
	// At each mean loss, sweep mean burst length. With a fully-lossy BAD state
	// (badLoss=1) every packet in BAD drops, so a drop run equals the BAD dwell and
	// the realized mean burst lands on the target 1/geR exactly; the marginal loss is
	// then just the bad fraction p/(p+r). This is the textbook simple Gilbert model.
	const badLoss = 1.0
	conds := []geCond{
		newGECond(0.10, 2, badLoss), newGECond(0.10, 5, badLoss), newGECond(0.10, 10, badLoss),
		newGECond(0.20, 2, badLoss), newGECond(0.20, 5, badLoss), newGECond(0.20, 10, badLoss),
	}
	const (
		lat     = 200 * time.Millisecond
		offered = 20.0
		dur     = 2.5
		payload = 1316
	)
	fmt.Printf("# Bursty-loss survivability — Gilbert-Elliott (correlated) vs i.i.d.\n")
	fmt.Printf("# live, payload %d, latency budget %v, offered %.0f Mbps, %d reps (median)\n", payload, lat, offered, reps)
	fmt.Printf("# At FIXED mean loss, mean burst length grows (2→5→10 pkts). The question:\n")
	fmt.Printf("# does delivery degrade as bursts lengthen — the regime where an i.i.d.-sized FEC\n")
	fmt.Printf("# controller, dimensioned for the average loss, silently under-protects a long run?\n")
	fmt.Printf("# 'loss/burst' = the marginal loss and mean burst length the relay actually realized.\n")
	fmt.Printf("# Loom: proactive RLNC, redundancy %.0f%%, generation %d.  SRT/RIST: NACK ARQ.\n\n", loomRedundancy*100, loomGenSize)

	for _, d := range delays {
		rtt := 2 * d
		for _, c := range conds {
			sc := scenario{
				group:   "ge",
				name:    fmt.Sprintf("%3dms RTT %2.0f%% loss b=%2.0f", rtt.Milliseconds(), c.meanLoss*100, c.meanBurst),
				enc:     "none",
				mode:    "live",
				payload: payload,
				latency: lat,
				offered: offered,
				durSec:  dur,
				im: impairment{
					delay:     d,
					geBadLoss: c.badLoss,
					geP:       c.p,
					geR:       c.rr,
					// geGoodLoss stays 0: the GOOD state is lossless.
				},
			}
			for _, t := range transports {
				cell := make([]result, 0, reps)
				for rep := 0; rep < reps; rep++ {
					cell = append(cell, runOne(t, sc))
					time.Sleep(250 * time.Millisecond)
				}
				res := medianResult(cell)
				// Recovery overhead: repair symbols (Loom) or retransmits (SRT/RIST),
				// as a fraction of the source packets sent — what recovery cost on the wire.
				ovhd := 0.0
				if res.sentMsgs > 0 {
					ovhd = 100 * float64(res.ns.fecExtraSent+res.ns.retransmits) / float64(res.sentMsgs)
				}
				fmt.Printf("%-8s | %-25s | %s  ovhd=%4.0f%%  loss/burst=%4.1f%%/%4.1f\n",
					t.name(), sc.name, oneLine(res), ovhd, res.relayLossFrac*100, res.relayMeanBurst)
			}
			fmt.Println()
		}
	}
}
