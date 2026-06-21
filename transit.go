package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	igrade "github.com/zsiec/impair/grade"
	ioracle "github.com/zsiec/impair/oracle"
	irelay "github.com/zsiec/impair/relay"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iscn "github.com/zsiec/impair/scenario"
	istat "github.com/zsiec/impair/stat"
	iwire "github.com/zsiec/impair/wire"
)

// runRepeated runs reps cells and returns the worst-verdict rep (so any FAIL
// surfaces) annotated with a bootstrap CI on delivery% across the reps.
func runRepeated(t transport, base scenario, pn string, sc iscn.Scenario, reps int) ires.Result {
	rr := make([]ires.Result, 0, reps)
	var samples []float64
	for i := 0; i < reps; i++ {
		r := runTransitCell(t, base, pn, sc, 0)
		rr = append(rr, r)
		if r.Err == "" {
			if d, ok := r.Metrics["deliveryPct"]; ok {
				samples = append(samples, d)
			}
		}
	}
	rep := rr[0]
	for _, r := range rr[1:] {
		if r.Verdict() > rep.Verdict() {
			rep = r
		}
	}
	if len(samples) > 0 {
		ci := istat.BootstrapMeanCI(samples, 0.025, 2000, 1)
		if rep.Metrics == nil {
			rep.Metrics = map[string]float64{}
		}
		rep.Metrics["deliveryPctMean"] = ci.Mean
		rep.Metrics["deliveryPctLo"] = ci.Lo
		rep.Metrics["deliveryPctHi"] = ci.Hi
		rep.Metrics["reps"] = float64(len(rr))
	}
	return rep
}

// runTransit is the P1 thesis vertical: drive each real SRT stack through the
// deterministic impair engine (as a UDP relay), observe the SRT wire, grade with
// the protocol-aware oracle, and emit the static conformance matrix.
func runTransit(outDir string, reps int) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if reps < 1 {
		reps = 1
	}
	libs := []transport{gosrtTransport{}, srtgoTransport{}}
	// SUT base config: plain live SRT, 1316B payload, 120ms TSBPD budget. The
	// impairment comes entirely from the impair engine in the relay (im stays zero).
	base := scenario{enc: "none", mode: "live", payload: 1316, latency: 120 * time.Millisecond}

	profileNames := []string{"clean", "lossy-burst", "lte-congested"}
	profiles := iscn.Examples()

	var results []ires.Result
	emit := func(r ires.Result) {
		results = append(results, r)
		fmt.Printf("%-10s %-14s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	for _, pn := range profileNames {
		sc, ok := profiles[pn]
		if !ok {
			return fmt.Errorf("unknown impair profile %q", pn)
		}
		// Tier-2 Go SUTs: reps with a bootstrap CI on delivery (distribution-
		// reproducible results -> a bounded verdict, not a single point).
		for _, t := range libs {
			emit(runRepeated(t, base, pn, sc, reps))
		}
		// Reference C++ libsrt as a black-box (opaque) SUT — graded from the wire
		// alone, single rep (subprocess is slow).
		emit(runTransitLibsrt(pn, sc))
		// Negative control: a real SUT with harness-injected receiver corruption,
		// proving the oracle bites (delivery-integrity must FAIL).
		bc := runTransitCell(srtgoTransport{}, base, pn, sc, 0.03)
		bc.Lib = "broken-ctl"
		emit(bc)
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

func runTransitCell(t transport, base scenario, profName string, sc iscn.Scenario, corruptPct float64) ires.Result {
	res := ires.Result{Lib: t.name(), Scenario: profName}
	corruptEvery := 0
	if corruptPct > 0 {
		corruptEvery = int(1 / corruptPct) // fault-injection: simulate the SUT delivering corrupt bytes

	}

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
		recvN := 0
		buf := make([]byte, transitPayload*2)
		for {
			n, rerr := conn.Read(buf)
			if n >= 8 {
				recvN++
				seq := binary.BigEndian.Uint32(buf[0:4])
				switch {
				case corruptEvery > 0 && recvN%corruptEvery == 0:
					corrupt++ // injected fault: this SUT "delivered" a corrupt message
				case binary.BigEndian.Uint32(buf[4:8]) == seq^contentMask:
					seen[seq] = true
				default:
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
		Obs: obsv,
		Input: igrade.Input{
			Lib:           t.name(),
			Scenario:      profName,
			LossInjected:  profName != "clean",
			SentMsgs:      sent,
			DeliveredMsgs: rx.delivered,
			CorruptMsgs:   rx.corrupt,
			RelayDropped:  st.Dropped,
			Metrics: map[string]float64{
				"sent":          float64(sent),
				"delivered":     float64(rx.delivered),
				"deliveryPct":   deliveryPct,
				"relayDropped":  float64(st.Dropped),
				"naks":          float64(obsv.RetransReqs),
				"retransmitted": float64(obsv.Retransmitted),
				"acks":          float64(obsv.ACKs),
			},
		},
	}
	return ioracle.ResultFor(in)
}

// runTransitLibsrt drives the reference C++ libsrt (via ffmpeg's libsrt-backed
// srt:// protocol) through the impair relay: an SRT listener sinks the stream, a
// caller streams a paced test source through the relay, and the SRT wire is
// graded by the opaque (wire-only) oracle. No Docker needed; the QIR-style
// container contract is the eventual production form of this same bridge.
func runTransitLibsrt(profName string, sc iscn.Scenario) ires.Result {
	res := ires.Result{Lib: "libsrt", Scenario: profName}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		res.Checks = []ires.Check{{Name: "available", Verdict: ires.Unsupported, Detail: "ffmpeg (libsrt) not found"}}
		return res
	}
	eng, err := iscn.Build(sc)
	if err != nil {
		res.Err = "build: " + err.Error()
		return res
	}
	lport, err := freeUDPPort()
	if err != nil {
		res.Err = "port: " + err.Error()
		return res
	}
	lAddr := fmt.Sprintf("127.0.0.1:%d", lport)

	// 1. libsrt receiver: SRT listener -> null sink.
	recv := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-i", fmt.Sprintf("srt://%s?mode=listener&latency=120", lAddr), "-f", "null", "-")
	if err := recv.Start(); err != nil {
		res.Err = "receiver start: " + err.Error()
		return res
	}
	defer func() {
		if recv.Process != nil {
			_ = recv.Process.Kill()
			_ = recv.Wait()
		}
	}()
	time.Sleep(800 * time.Millisecond) // let the listener bind

	// 2. relay: forwards to the libsrt listener; taps the wire to the observer.
	obs := iwire.NewObserver()
	rl, err := irelay.New(eng, lAddr, obs.Observe)
	if err != nil {
		res.Err = "relay: " + err.Error()
		return res
	}
	defer rl.Close()

	// 3. libsrt sender: paced test stream -> caller -> relay.
	send := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-re",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=30", "-t", "6",
		"-c:v", "libx264", "-preset", "ultrafast", "-b:v", "2M",
		"-f", "mpegts", fmt.Sprintf("srt://%s?mode=caller&latency=120", rl.Addr()))
	_ = send.Run() // a caller error is itself evidence (handshake oracle catches it)

	time.Sleep(time.Second) // drain ARQ/TSBPD
	rl.Close()              // stop the relay loop before snapshotting the observer
	obsv := obs.Observation()
	st := rl.Stats()

	in := ioracle.Input{
		Obs: obsv,
		Input: igrade.Input{
			Lib:          "libsrt",
			Scenario:     profName,
			LossInjected: profName != "clean",
			Opaque:       true,
			RelayDropped: st.Dropped,
			Metrics: map[string]float64{
				"relayDropped":  float64(st.Dropped),
				"relayFwd":      float64(st.Forwarded),
				"dataPackets":   float64(obsv.DataPackets),
				"naks":          float64(obsv.RetransReqs),
				"retransmitted": float64(obsv.Retransmitted),
				"acks":          float64(obsv.ACKs),
			},
		},
	}
	return ioracle.ResultFor(in)
}

func freeUDPPort() (int, error) {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return 0, err
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port, nil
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
