package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iristoracle "github.com/zsiec/impair/ristoracle"
	iristrelay "github.com/zsiec/impair/ristrelay"
	iristwire "github.com/zsiec/impair/ristwire"
	iscn "github.com/zsiec/impair/scenario"
	ristgo "github.com/zsiec/ristgo"
)

// runRist is the P2 RIST conformance vertical — the SRT template cloned to a
// second protocol: drive ristgo (RIST Simple Profile, RTP/RTCP two-port) through
// the deterministic impair engine via the dual-port RIST relay, observe the
// RTP/RTCP wire, grade with the RIST oracle, and emit the matrix.
func runRist(outDir string, reps int) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if reps < 1 {
		reps = 1
	}
	profileNames := []string{"clean", "lossy-burst", "lte-congested"}
	profiles := iscn.Examples()

	var results []ires.Result
	for _, pn := range profileNames {
		sc := profiles[pn]
		// worst-verdict rep surfaces (single observer per rep; RIST is opaque-ish
		// here — we have delivery from our own Read loop, so non-opaque).
		var rep ires.Result
		for i := 0; i < reps; i++ {
			r := runRistCell("ristgo", pn, sc)
			if i == 0 || r.Verdict() > rep.Verdict() {
				rep = r
			}
		}
		results = append(results, rep)
		fmt.Printf("%-7s %-14s -> %-11s %s\n", "ristgo", pn, rep.Verdict(), checkSummary(rep))
	}

	m := ires.NewMatrix("Impair/Transit-WPT — RIST conformance", time.Now().UTC().Format(time.RFC3339), results)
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

func runRistCell(lib, profName string, sc iscn.Scenario) ires.Result {
	res := ires.Result{Lib: lib, Scenario: profName}
	eng, err := iscn.Build(sc)
	if err != nil {
		res.Err = "build: " + err.Error()
		return res
	}
	rport, err := freeEvenPort()
	if err != nil {
		res.Err = "port: " + err.Error()
		return res
	}
	recvAddr := fmt.Sprintf("127.0.0.1:%d", rport)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	opts := []ristgo.Option{ristgo.WithProfile(ristgo.ProfileSimple), ristgo.WithBuffer(120 * time.Millisecond)}
	recv, err := ristgo.Listen(ctx, recvAddr, opts...)
	if err != nil {
		res.Err = "listen: " + err.Error()
		return res
	}
	defer recv.Close()

	obs := iristwire.NewObserver()
	rl, err := iristrelay.New(eng, recvAddr, obs.Observe)
	if err != nil {
		res.Err = "relay: " + err.Error()
		return res
	}
	defer rl.Close()

	// Receiver goroutine: read seq-tagged messages, track delivery + corruption.
	type rxR struct{ delivered, corrupt int }
	rxCh := make(chan rxR, 1)
	go func() {
		seen := map[uint32]bool{}
		corrupt := 0
		buf := make([]byte, transitPayload*2)
		for {
			n, rerr := recv.Read(buf)
			if n >= 8 {
				seq := binary.BigEndian.Uint32(buf[0:4])
				if binary.BigEndian.Uint32(buf[4:8]) == seq^contentMask {
					seen[seq] = true
				} else {
					corrupt++
				}
			}
			if rerr != nil {
				break
			}
		}
		rxCh <- rxR{delivered: len(seen), corrupt: corrupt}
	}()

	send, err := ristgo.Dial(ctx, rl.RTPAddr(), opts...)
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

	time.Sleep(2 * time.Second) // drain ARQ
	_ = send.Close()
	_ = recv.Close() // unblock the read loop
	var rx rxR
	select {
	case rx = <-rxCh:
	case <-time.After(3 * time.Second):
	}
	rl.Close()
	obsv := obs.Observation()
	st := rl.Stats()

	deliveryPct := 0.0
	if sent > 0 {
		deliveryPct = 100 * float64(rx.delivered) / float64(sent)
	}
	in := iristoracle.Input{
		Lib:           lib,
		Scenario:      profName,
		LossInjected:  profName != "clean",
		SentMsgs:      sent,
		DeliveredMsgs: rx.delivered,
		CorruptMsgs:   rx.corrupt,
		RelayDropped:  st.Dropped,
		Obs:           obsv,
		Metrics: map[string]float64{
			"sent": float64(sent), "delivered": float64(rx.delivered), "deliveryPct": deliveryPct,
			"relayDropped": float64(st.Dropped), "rtpPackets": float64(obsv.RTPPackets),
			"rtcpPackets": float64(obsv.RTCPPackets), "retransmitted": float64(obsv.Retransmitted),
		},
	}
	return iristoracle.ResultFor(in)
}

// freeEvenPort finds a free even UDP port on 127.0.0.1 whose successor is free
// (RIST Simple needs the even media port + the odd RTCP port).
func freeEvenPort() (int, error) {
	for tries := 0; tries < 64; tries++ {
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err != nil {
			continue
		}
		p := c.LocalAddr().(*net.UDPAddr).Port
		c.Close()
		if p%2 != 0 {
			continue
		}
		c2, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p + 1})
		if err != nil {
			continue
		}
		c2.Close()
		return p, nil
	}
	return 0, fmt.Errorf("no free even UDP port pair")
}
