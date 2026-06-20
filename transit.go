package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"time"

	ioracle "github.com/zsiec/impair/oracle"
	irelay "github.com/zsiec/impair/relay"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iscn "github.com/zsiec/impair/scenario"
	iwire "github.com/zsiec/impair/wire"
)

// runTransit is the P1 thesis vertical: drive each real SRT stack through the
// deterministic impair engine (as a UDP relay), observe the SRT wire, grade with
// the protocol-aware oracle, and emit the static conformance matrix.
func runTransit(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	libs := []transport{gosrtTransport{}, srtgoTransport{}}
	// SUT base config: plain live SRT, 1316B payload, 120ms TSBPD budget. The
	// impairment comes entirely from the impair engine in the relay (im stays zero).
	base := scenario{enc: "none", mode: "live", payload: 1316, latency: 120 * time.Millisecond}

	profileNames := []string{"clean", "lossy-burst", "lte-congested"}
	profiles := iscn.Examples()

	var results []ires.Result
	for _, pn := range profileNames {
		sc, ok := profiles[pn]
		if !ok {
			return fmt.Errorf("unknown impair profile %q", pn)
		}
		for _, t := range libs {
			r := runTransitCell(t, base, pn, sc)
			results = append(results, r)
			fmt.Printf("%-7s %-14s -> %-11s %s\n", t.name(), pn, r.Verdict(), checkSummary(r))
		}
	}

	m := ires.NewMatrix("Impair/Transit-WPT — SRT conformance", time.Now().UTC().Format(time.RFC3339), results)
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

const transitN = 1200
const transitPayload = 1316
const contentMask = 0xA5A5A5A5

type rxOut struct {
	delivered int
	corrupt   int
}

func runTransitCell(t transport, base scenario, profName string, sc iscn.Scenario) ires.Result {
	res := ires.Result{Lib: t.name(), Scenario: profName}

	eng, err := iscn.Build(sc)
	if err != nil {
		res.Err = "build: " + err.Error()
		return res
	}
	ln, err := t.listen("127.0.0.1:0", base)
	if err != nil {
		res.Err = "listen: " + err.Error()
		return res
	}
	defer ln.Close()

	obs := iwire.NewObserver()
	rl, err := irelay.New(eng, ln.addr(), obs.Observe)
	if err != nil {
		res.Err = "relay: " + err.Error()
		return res
	}

	connCh := make(chan benchConn, 1)
	rxCh := make(chan rxOut, 1)
	go func() {
		conn, err := ln.accept()
		if err != nil {
			connCh <- nil
			rxCh <- rxOut{}
			return
		}
		connCh <- conn
		seen := map[uint32]bool{}
		corrupt := 0
		buf := make([]byte, transitPayload*2)
		for {
			n, rerr := conn.Read(buf)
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
		rxCh <- rxOut{delivered: len(seen), corrupt: corrupt}
	}()

	// Dial the relay (retry against the handshake/listener race).
	var sender benchConn
	for i := 0; i < 30; i++ {
		sender, err = t.dial(rl.Addr(), base)
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		rl.Close()
		res.Err = "dial: " + err.Error()
		return res
	}

	// Paced send (~5 Mbps, below every profile's bandwidth cap so loss/delay —
	// not saturation — drives the result) of seq-tagged messages.
	const rate = 5e6 / 8.0 // bytes/sec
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
		if _, werr := sender.Write(msg); werr != nil {
			break
		}
		sent++
		sentBytes += transitPayload
	}

	time.Sleep(2 * time.Second) // drain: let ARQ retransmits / TSBPD settle

	// Stop the receiver, then snapshot wire + relay ground truth.
	var rxConn benchConn
	select {
	case rxConn = <-connCh:
	case <-time.After(time.Second):
	}
	if rxConn != nil {
		_ = rxConn.Close()
	}
	_ = sender.Close()

	var rx rxOut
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
	in := ioracle.Input{
		Lib:           t.name(),
		Scenario:      profName,
		LossInjected:  profName != "clean",
		SentMsgs:      sent,
		DeliveredMsgs: rx.delivered,
		CorruptMsgs:   rx.corrupt,
		RelayDropped:  st.Dropped,
		Obs:           obsv,
		Metrics: map[string]float64{
			"sent":          float64(sent),
			"delivered":     float64(rx.delivered),
			"deliveryPct":   deliveryPct,
			"relayDropped":  float64(st.Dropped),
			"naks":          float64(obsv.NAKs),
			"retransmitted": float64(obsv.Retransmitted),
			"acks":          float64(obsv.ACKs),
		},
	}
	return ioracle.ResultFor(in)
}

func checkSummary(r ires.Result) string {
	if r.Err != "" {
		return "ERR " + r.Err
	}
	s := ""
	for _, c := range r.Checks {
		if c.Verdict != ires.Pass {
			s += fmt.Sprintf("[%s:%s] ", c.Name, c.Verdict)
		}
	}
	if s == "" {
		s = "(all checks pass)"
	}
	return s
}

func writeFile(path string, fn func(*os.File) error) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn(f)
}
