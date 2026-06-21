package main

import (
	"fmt"
	"time"
)

// runSurvive runs the heavy-loss survivability comparison across two regimes — a
// LAN round trip and a long-haul round trip — at a fixed live workload and an
// equal latency budget, swept across escalating packet loss, for every transport.
//
// The point of the RTT axis: ARQ recovers loss by retransmission, which costs a
// round trip, so at a LAN RTT the 200 ms budget fits ~10 retransmit rounds and SRT
// recovers heavy loss fine. At a long-haul RTT the budget can no longer fit even
// one retransmit in time — the ARQ wall — and only proactive coding (Loom)
// survives. Loom also delivers at a fraction of the latency in both regimes, since
// it releases a generation the instant it decodes rather than holding the buffer.
func runSurvive(reps int) {
	transports := []transport{gosrtTransport{}, srtgoTransport{}, ristgoTransport{}, loomTransport{}, loomTransport{sliding: true}}
	type cond struct {
		delay time.Duration // one-way
		loss  float64
	}
	conds := []cond{
		{10 * time.Millisecond, 0.10}, {10 * time.Millisecond, 0.20}, {10 * time.Millisecond, 0.30},
		{150 * time.Millisecond, 0.10}, {150 * time.Millisecond, 0.20}, {150 * time.Millisecond, 0.30},
	}
	const (
		lat     = 200 * time.Millisecond
		offered = 20.0
		dur     = 2.5
		payload = 1316
	)
	fmt.Printf("# Heavy-loss survivability — coding vs ARQ\n")
	fmt.Printf("# live, payload %d, latency budget %v, offered %.0f Mbps, %d reps (median)\n", payload, lat, offered, reps)
	fmt.Printf("# Loom: proactive RLNC, redundancy %.0f%%, generation %d.  SRT/RIST: NACK ARQ.\n", loomRedundancy*100, loomGenSize)
	fmt.Printf("# 'deliv' = packets delivered in time; SRT/RIST p50≈budget (TSBPD hold), Loom p50≈arrival.\n\n")

	for _, c := range conds {
		rtt := 2 * c.delay
		sc := scenario{
			group:   "survive",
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
			// Recovery overhead: repair symbols (Loom) or retransmits (SRT/RIST),
			// as a fraction of the source packets sent — what recovery cost on the wire.
			ovhd := 0.0
			if res.sentMsgs > 0 {
				ovhd = 100 * float64(res.ns.fecExtraSent+res.ns.retransmits) / float64(res.sentMsgs)
			}
			fmt.Printf("%-8s | %-18s | %s  ovhd=%4.0f%%\n", t.name(), sc.name, oneLine(res), ovhd)
		}
		fmt.Println()
	}
}
