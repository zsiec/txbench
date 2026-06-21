package main

import (
	"fmt"
	"time"
)

// runLowLatency is the tight-latency-budget comparison: the operating point where
// Loom's sliding profile is meant to shine. At a generous budget the generation
// model already delivers early (it releases on decode), so there is no latency
// headroom for the sliding profile to win — and its adaptive band grows wide to
// minimize overhead, trading latency away. At a TIGHT budget the band stays small,
// so the sliding profile recovers within a few ms of arrival at a fraction of the
// generation model's overhead, while ARQ (SRT/RIST) cannot fit a retransmit round
// in the budget and falls back to raw loss.
//
// The columns to watch: deliv% (did it survive the loss in time), p50/p99 (delivery
// latency — coding releases on decode, ARQ holds to the budget), and ovhd% (repair
// or retransmit cost on the wire). The sliding profile's claim is gen-equal latency
// and delivery at materially lower overhead.
func runLowLatency(reps int) {
	transports := []transport{gosrtTransport{}, ristgoTransport{}, loomTransport{}, loomTransport{sliding: true}}
	type cond struct {
		delay time.Duration // one-way
		loss  float64
	}
	conds := []cond{
		{10 * time.Millisecond, 0.10}, {10 * time.Millisecond, 0.20},
		{50 * time.Millisecond, 0.10}, {50 * time.Millisecond, 0.20},
	}
	const (
		lat     = 60 * time.Millisecond // tight playout budget
		offered = 20.0
		dur     = 2.5
		payload = 1316
	)
	fmt.Printf("# Low-latency profile — tight %v budget, coding vs ARQ\n", lat)
	fmt.Printf("# live, payload %d, offered %.0f Mbps, %d reps (median)\n", payload, offered, reps)
	fmt.Printf("# loom = generation coder, loom-sld = band-form sliding profile (adaptive band).\n")
	fmt.Printf("# At this budget ARQ can fit ~one LAN retransmit and none at WAN; coding recovers proactively.\n\n")

	for _, c := range conds {
		rtt := 2 * c.delay
		sc := scenario{
			group:   "lowlat",
			name:    fmt.Sprintf("%3dms RTT %2.0f%% loss", rtt.Milliseconds(), c.loss*100),
			enc:     "none",
			mode:    "live",
			payload: payload,
			latency: lat,
			offered: offered,
			durSec:  dur,
			im:      impairment{lossPct: c.loss, delay: c.delay},
		}
		for _, t := range transports {
			cell := make([]result, 0, reps)
			for rep := 0; rep < reps; rep++ {
				cell = append(cell, runOne(t, sc))
				time.Sleep(250 * time.Millisecond)
			}
			res := medianResult(cell)
			ovhd := 0.0
			if res.sentMsgs > 0 {
				ovhd = 100 * float64(res.ns.fecExtraSent+res.ns.retransmits) / float64(res.sentMsgs)
			}
			fmt.Printf("%-8s | %-18s | %s  ovhd=%4.0f%%\n", t.name(), sc.name, oneLine(res), ovhd)
		}
		fmt.Println()
	}
}
