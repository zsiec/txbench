package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"time"

	ibond "github.com/zsiec/impair/bond"
	iengine "github.com/zsiec/impair/engine"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iristrelay "github.com/zsiec/impair/ristrelay"
	iscn "github.com/zsiec/impair/scenario"
	ristgo "github.com/zsiec/ristgo"
)

// runBond is the P2.6 SMPTE 2022-7 seamless-redundancy vertical: drive a REAL
// ristgo bonded sender/receiver over TWO independently-impaired links — each its
// own engine with an independent seeded substream (P2.1, scenario.BuildLink) —
// and grade the merge with the bonding oracle. The marquee row is
// "bond-burst-masked": link A suffers a GE burst while the clean redundant link B
// carries every packet, so the 2022-7 merge delivers 100% with zero gap. This is
// the multi-link payoff that the per-link substream design exists to prove.
func runBond(outDir string, reps int) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if reps < 1 {
		reps = 1
	}
	ex := iscn.Examples()
	clean, burst := ex["clean"], ex["lossy-burst"]
	// A link that goes fully DARK for 0.8s mid-stream (a real outage / path
	// failure), to exercise seamless failover onto the redundant path.
	failover := iscn.Scenario{Name: "failover", Seed: 1,
		Pipeline: []iscn.Stage{{Blackhole: &iscn.BlackholeParams{StartMs: 1200, EndMs: 2000}}}}

	// Each scenario builds its two per-link engines. gapsZero marks the runs where
	// at least one link is provably clean, so every sequence survives on that link
	// and the all-link-loss count is exactly 0 (the oracle then FAILs any merge
	// shortfall instead of merely warning).
	scns := []struct {
		name     string
		engines  func() ([]*iengine.Engine, error)
		gapsZero bool
	}{
		{
			name:     "bond-clean", // both paths pristine — redundancy not exercised
			engines:  func() ([]*iengine.Engine, error) { return buildLinks(clean, clean) },
			gapsZero: true,
		},
		{
			name:     "bond-burst-masked", // link A bursts, link B clean -> 0 gap, all masked
			engines:  func() ([]*iengine.Engine, error) { return buildPair(burst, clean) },
			gapsZero: true,
		},
		{
			name:     "bond-both-lossy", // two INDEPENDENT GE links (BuildLink 0/1)
			engines:  func() ([]*iengine.Engine, error) { return buildLinks(burst, burst) },
			gapsZero: false,
		},
		{
			name:     "bond-failover", // link A goes fully DARK 1.2-2.0s; link B clean -> 0 gap, masked
			engines:  func() ([]*iengine.Engine, error) { return buildPair(failover, clean) },
			gapsZero: true,
		},
	}

	var results []ires.Result
	emit := func(r ires.Result) {
		results = append(results, r)
		fmt.Printf("%-9s %-18s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	for _, s := range scns {
		var rep ires.Result
		for i := 0; i < reps; i++ {
			r := runBondCell(s.name, s.engines, s.gapsZero)
			if i == 0 || r.Verdict() > rep.Verdict() {
				rep = r
			}
		}
		emit(rep)
	}

	m := ires.NewMatrix("Impair/Transit-WPT — RIST 2022-7 bonding", time.Now().UTC().Format(time.RFC3339), results)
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

// buildLinks builds two engines from (possibly identical) per-link scenarios
// using BuildLink, so even identical-parameter links draw INDEPENDENT loss (the
// 2022-7 premise). Use it when the two links share a profile.
func buildLinks(a, b iscn.Scenario) ([]*iengine.Engine, error) {
	ea, err := iscn.BuildLink(a, 0)
	if err != nil {
		return nil, err
	}
	eb, err := iscn.BuildLink(b, 1)
	if err != nil {
		return nil, err
	}
	return []*iengine.Engine{ea, eb}, nil
}

// buildPair builds two engines from DISTINCT per-link scenarios (e.g. bursty +
// clean); since the scenarios already differ, plain Build keeps each link's draws
// self-contained.
func buildPair(a, b iscn.Scenario) ([]*iengine.Engine, error) {
	ea, err := iscn.Build(a)
	if err != nil {
		return nil, err
	}
	eb, err := iscn.Build(b)
	if err != nil {
		return nil, err
	}
	return []*iengine.Engine{ea, eb}, nil
}

func runBondCell(name string, mkEngines func() ([]*iengine.Engine, error), gapsZero bool) ires.Result {
	res := ires.Result{Lib: "ristgo", Scenario: name}
	engs, err := mkEngines()
	if err != nil {
		res.Err = "build: " + err.Error()
		return res
	}
	nLinks := len(engs)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := []ristgo.Option{ristgo.WithProfile(ristgo.ProfileSimple), ristgo.WithBuffer(120 * time.Millisecond)}

	// Bonded receiver: one even media port (+odd RTCP) per path; it merges by seq.
	recvAddrs := make([]string, nLinks)
	for i := range recvAddrs {
		p, err := freeEvenPort()
		if err != nil {
			res.Err = "port: " + err.Error()
			return res
		}
		recvAddrs[i] = fmt.Sprintf("127.0.0.1:%d", p)
	}
	recv, err := ristgo.ListenBonded(ctx, recvAddrs, opts...)
	if err != nil {
		res.Err = "listen: " + err.Error()
		return res
	}
	defer recv.Close()

	// One impairing relay per link (independent engine), each forwarding its link
	// to the receiver's matching path. The relays are the per-link impairment; the
	// 2022-7 merge is ristgo's.
	relays := make([]*iristrelay.Relay, nLinks)
	defer func() {
		for _, rl := range relays {
			if rl != nil {
				rl.Close()
			}
		}
	}()
	relayAddrs := make([]string, nLinks)
	for i := 0; i < nLinks; i++ {
		rl, err := iristrelay.New(engs[i], recvAddrs[i], nil)
		if err != nil {
			res.Err = "relay: " + err.Error()
			return res
		}
		relays[i] = rl
		relayAddrs[i] = rl.RTPAddr()
	}

	// Receiver goroutine: count distinct seqs the merged output delivered.
	rxCh := make(chan int, 1)
	go func() {
		seen := map[uint32]bool{}
		buf := make([]byte, transitPayload*2)
		for {
			n, rerr := recv.Read(buf)
			if n >= 8 {
				seq := binary.BigEndian.Uint32(buf[0:4])
				if binary.BigEndian.Uint32(buf[4:8]) == seq^contentMask {
					seen[seq] = true
				}
			}
			if rerr != nil {
				break
			}
		}
		rxCh <- len(seen)
	}()

	// Bonded sender: dials both relay RTP addresses and emits the SAME media on
	// both paths (seamless redundancy).
	send, err := ristgo.DialBonded(ctx, relayAddrs, opts...)
	if err != nil {
		res.Err = "dial: " + err.Error()
		return res
	}

	const rate = 5e6 / 8.0
	start := time.Now()
	var sentBytes float64
	sent := 0
	msg := make([]byte, transitPayload)
	for i := 0; i < transitN; i++ {
		if d := time.Until(start.Add(time.Duration(sentBytes / rate * float64(time.Second)))); d > 0 {
			time.Sleep(d)
		}
		binary.BigEndian.PutUint32(msg[0:4], uint32(i))
		binary.BigEndian.PutUint32(msg[4:8], uint32(i)^contentMask)
		if _, werr := send.Write(msg); werr != nil {
			break
		}
		sent++
		sentBytes += transitPayload
	}

	time.Sleep(2 * time.Second) // drain the merge buffer
	_ = send.Close()
	_ = recv.Close() // unblock the read loop
	var delivered int
	select {
	case delivered = <-rxCh:
	case <-time.After(3 * time.Second):
	}
	for _, rl := range relays {
		rl.Close()
	}

	perLinkDrops := make([]int, nLinks)
	for i, rl := range relays {
		perLinkDrops[i] = int(rl.Stats().Dropped)
	}
	gaps := -1 // unknown without exact per-seq ledgers
	if gapsZero {
		gaps = 0 // a provably-clean link carried every sequence
	}

	in := ibond.Input{
		Lib: "ristgo", Scenario: name, Links: nLinks, Total: sent,
		Delivered: delivered, PerLinkDrops: perLinkDrops, Gaps: gaps,
		Metrics: map[string]float64{
			"sent":       float64(sent),
			"delivered":  float64(delivered),
			"linkADrops": float64(perLinkDrops[0]),
			"linkBDrops": float64(perLinkDrops[1]),
		},
	}
	return ibond.ResultFor(in)
}
