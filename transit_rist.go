package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	igrade "github.com/zsiec/impair/grade"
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
	emit := func(r ires.Result) {
		results = append(results, r)
		fmt.Printf("%-9s %-14s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	for _, pn := range profileNames {
		sc := profiles[pn]
		// ristgo (Go RIST core): instrumented — we own the receiver Read loop, so
		// application delivery is measured and the run is graded non-opaque. The
		// worst-verdict rep surfaces (any transient FAIL is never hidden).
		var rep ires.Result
		for i := 0; i < reps; i++ {
			r := runRistCell("ristgo", pn, sc)
			if i == 0 || r.Verdict() > rep.Verdict() {
				rep = r
			}
		}
		emit(rep)
		// Cross-implementation black-box SUTs through the SAME dual-port relay,
		// graded WIRE-ONLY by the RIST oracle (Opaque=true → delivery/integrity are
		// n/a; ARQ is judged from observed retransmits + the relay drop ledger).
		// Mirrors transit.go's opaque libsrt bridge. Single rep (subprocess is slow).
		emit(runRistLibrist(pn, sc))
		emit(runRistRistrust(pn, sc))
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
		Obs: obsv,
		Input: igrade.Input{
			Lib:           lib,
			Scenario:      profName,
			LossInjected:  profName != "clean",
			SentMsgs:      sent,
			DeliveredMsgs: rx.delivered,
			CorruptMsgs:   rx.corrupt,
			RelayDropped:  st.Dropped,
			Metrics: map[string]float64{
				"sent": float64(sent), "delivered": float64(rx.delivered), "deliveryPct": deliveryPct,
				"relayDropped": float64(st.Dropped), "rtpPackets": float64(obsv.DataPackets),
				"rtcpPackets": float64(obsv.ControlPackets), "retransmitted": float64(obsv.Retransmitted),
			},
		},
	}
	return iristoracle.ResultFor(in)
}

// --- cross-implementation opaque RIST SUTs (subprocess, graded wire-only) ---

// runRistLibrist drives the C reference libRIST (its ristsender/ristreceiver CLI
// tools, RIST Simple Profile) through the dual-port impair relay: a ristreceiver
// listener sinks the stream, a ristsender caller streams a paced UDP-fed test
// source through the relay, and the RIST wire is graded by the opaque (wire-only)
// oracle. Tools are located via $RISTGO_LIBRIST_TOOLS (the libRIST build/tools
// dir) or ~/dev/librist/build/tools; the shared library is loaded from its
// parent via DYLD_LIBRARY_PATH. No Docker needed; the QIR-style container
// contract is the eventual production form of this same bridge.
func runRistLibrist(profName string, sc iscn.Scenario) ires.Result {
	res := ires.Result{Lib: "librist", Scenario: profName}
	senderBin, recvBin, dylibDir := libristTools()
	if senderBin == "" || recvBin == "" {
		res.Checks = []ires.Check{{Name: "available", Verdict: ires.Unsupported,
			Detail: "libRIST tools (ristsender/ristreceiver) not found; set RISTGO_LIBRIST_TOOLS"}}
		return res
	}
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
	feedPort, err := freeUDPPort()
	if err != nil {
		res.Err = "port: " + err.Error()
		return res
	}
	sinkPort, err := freeUDPPort()
	if err != nil {
		res.Err = "port: " + err.Error()
		return res
	}
	recvAddr := fmt.Sprintf("127.0.0.1:%d", rport)
	env := append(os.Environ(), loaderEnv(dylibDir))

	// Drain the receiver's decoded UDP output so libRIST never blocks (and the
	// kernel never bounces an ICMP port-unreachable back at it).
	sink, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: sinkPort})
	if err != nil {
		res.Err = "sink: " + err.Error()
		return res
	}
	defer sink.Close()
	go drainUDP(sink)

	// 1. libRIST receiver (listener) binds rport/rport+1 before the relay forwards.
	recv := exec.Command(recvBin, "-p", "0", "-b", "200",
		"-i", fmt.Sprintf("rist://@%s", recvAddr),
		"-o", fmt.Sprintf("udp://127.0.0.1:%d", sinkPort))
	recv.Env = env
	if err := recv.Start(); err != nil {
		res.Err = "receiver start: " + err.Error()
		return res
	}
	defer killProc(recv)
	// A discarded readiness signal would let a receiver that exec'd then died
	// (e.g. dylib not found) pass as a near-green run: the relay still taps the
	// sender's RTP, so the opaque oracle would only Warn. Treat "never bound" as a
	// setup ERROR so it is distinguishable from a genuine wire verdict.
	if !waitUDPBound(rport, 5*time.Second) {
		res.Err = "receiver never bound " + recvAddr + " (start failed?)"
		return res
	}

	// 2. relay forwards to the receiver; taps the RIST wire to the observer.
	obs := iristwire.NewObserver()
	rl, err := iristrelay.New(eng, recvAddr, obs.Observe)
	if err != nil {
		res.Err = "relay: " + err.Error()
		return res
	}
	defer rl.Close()

	// 3. libRIST sender (caller) reads udp://@feedPort, sends RIST to the relay.
	send := exec.Command(senderBin, "-p", "0", "-b", "200",
		"-i", fmt.Sprintf("udp://@127.0.0.1:%d", feedPort),
		"-o", fmt.Sprintf("rist://%s", rl.RTPAddr()))
	send.Env = env
	if err := send.Start(); err != nil {
		res.Err = "sender start: " + err.Error()
		return res
	}
	defer killProc(send)
	if !waitUDPBound(feedPort, 5*time.Second) {
		res.Err = fmt.Sprintf("sender never bound udp feed port %d (start failed?)", feedPort)
		return res
	}

	// 4. paced test source -> the sender's UDP input.
	feed, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: feedPort})
	if err != nil {
		res.Err = "feed: " + err.Error()
		return res
	}
	sent := paceRist(func(b []byte) error { _, e := feed.Write(b); return e })
	feed.Close()

	time.Sleep(2 * time.Second) // drain: let RTCP NACK -> RTP retransmit settle
	rl.Close()                  // stop the relay loops before snapshotting the observer
	obsv := obs.Observation()
	st := rl.Stats()
	return iristoracle.ResultFor(opaqueRistInput("librist", profName, st, obsv, sent))
}

// runRistRistrust drives the Rust ristrust (its example sender/receiver, RIST
// Simple Profile) through the dual-port impair relay: the receiver example
// listens (its stdout payloads are discarded), the sender example dials the
// relay and is fed a paced test source on stdin, and the RIST wire is graded by
// the opaque (wire-only) oracle. Binaries are located via $RISTRUST_DIR or
// ~/dev/ristrust; build them with
// `cargo build --release --example sender --example receiver -p rist`.
func runRistRistrust(profName string, sc iscn.Scenario) ires.Result {
	res := ires.Result{Lib: "ristrust", Scenario: profName}
	senderBin := ristrustExample("sender")
	recvBin := ristrustExample("receiver")
	if senderBin == "" || recvBin == "" {
		res.Checks = []ires.Check{{Name: "available", Verdict: ires.Unsupported,
			Detail: "ristrust examples not built; set RISTRUST_DIR or `cargo build --release --example sender --example receiver -p rist`"}}
		return res
	}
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

	// 1. ristrust receiver (listener); decoded payloads to stdout are discarded
	// (nil Stdout/Stderr -> the null device).
	recv := exec.Command(recvBin, fmt.Sprintf("rist://%s?buffer=200", recvAddr))
	if err := recv.Start(); err != nil {
		res.Err = "receiver start: " + err.Error()
		return res
	}
	defer killProc(recv)
	// "Never bound" = a setup ERROR (see runRistLibrist), not a wire verdict.
	if !waitUDPBound(rport, 5*time.Second) {
		res.Err = "receiver never bound " + recvAddr + " (start failed?)"
		return res
	}

	// 2. relay forwards to the receiver; taps the RIST wire to the observer.
	obs := iristwire.NewObserver()
	rl, err := iristrelay.New(eng, recvAddr, obs.Observe)
	if err != nil {
		res.Err = "relay: " + err.Error()
		return res
	}
	defer rl.Close()

	// 3. ristrust sender (caller) reads media on stdin, sends RIST to the relay.
	send := exec.Command(senderBin, fmt.Sprintf("rist://%s?buffer=200", rl.RTPAddr()))
	stdin, err := send.StdinPipe()
	if err != nil {
		res.Err = "stdin: " + err.Error()
		return res
	}
	if err := send.Start(); err != nil {
		res.Err = "sender start: " + err.Error()
		return res
	}
	defer killProc(send)
	time.Sleep(300 * time.Millisecond) // let the caller establish before feeding

	// 4. paced test source -> the sender's stdin, BOUNDED. Unlike the librist UDP
	// feed (a datagram socket never blocks on subprocess liveness), a stdin pipe
	// fills its ~64KB buffer and blocks forever if the sender is alive but stops
	// draining (wedged mid-handshake). Since runRist drives cells sequentially,
	// that would starve the whole matrix. Feed on a goroutine and cap it; closing
	// stdin both EOFs a healthy sender and unblocks a wedged paceRist.
	const feedBudget = 20 * time.Second // ~2.5s of paced data + ample margin
	sentCh := make(chan int, 1)
	go func() { sentCh <- paceRist(func(b []byte) error { _, e := stdin.Write(b); return e }) }()
	sent := 0
	select {
	case sent = <-sentCh:
		_ = stdin.Close() // EOF to a healthy sender
	case <-time.After(feedBudget):
		_ = stdin.Close() // unblock the wedged paceRist goroutine; it drains to sentCh
		res.Err = "sender stalled (stdin feed exceeded budget)"
		return res // deferred killProc/rl.Close tear everything down
	}

	time.Sleep(2 * time.Second) // drain: let RTCP NACK -> RTP retransmit settle
	rl.Close()                  // stop the relay loops before snapshotting the observer
	obsv := obs.Observation()
	st := rl.Stats()
	return iristoracle.ResultFor(opaqueRistInput("ristrust", profName, st, obsv, sent))
}

// paceRist sends transitN seq-tagged 1316B messages at ~5 Mbps (below every
// profile's bandwidth cap, so loss/delay — not saturation — drives the result)
// through write, returning the count actually sent. Shared by the librist (UDP
// feed) and ristrust (stdin) bridges.
func paceRist(write func([]byte) error) int {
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
		if err := write(msg); err != nil {
			break
		}
		sent++
		sentBytes += transitPayload
	}
	return sent
}

// opaqueRistInput builds the wire-only RIST oracle input for an opaque SUT: no
// application delivery/integrity counts (Opaque=true → those checks report n/a),
// so ARQ is judged from observed retransmits and the relay's drop ground-truth.
func opaqueRistInput(lib, profName string, st iristrelay.Stats, obsv iristwire.Observation, fed int) iristoracle.Input {
	return iristoracle.Input{
		Obs: obsv,
		Input: igrade.Input{
			Lib:          lib,
			Scenario:     profName,
			LossInjected: profName != "clean",
			Opaque:       true,
			RelayDropped: st.Dropped,
			Metrics: map[string]float64{
				// "fedMsgs" = datagrams handed to the SUT input, NOT a transmission count
				// (the librist UDP feed never errors on subprocess death, so this is ~always
				// transitN); the real wire-side counts are rtpPackets / relayFwd.
				"fedMsgs":       float64(fed),
				"relayDropped":  float64(st.Dropped),
				"relayFwd":      float64(st.Forwarded),
				"rtpPackets":    float64(obsv.DataPackets),
				"rtcpPackets":   float64(obsv.ControlPackets),
				"naks":          float64(obsv.RetransReqs),
				"retransmitted": float64(obsv.Retransmitted),
			},
		},
	}
}

// libristTools locates the libRIST reference CLI tools and the directory holding
// the shared library (build/, the parent of build/tools/). Honors
// $RISTGO_LIBRIST_TOOLS (the libRIST build/tools dir); otherwise falls back to
// ~/dev/librist/build/tools. Returns empty strings when the tools are absent.
func libristTools() (sender, receiver, dylibDir string) {
	dir := os.Getenv("RISTGO_LIBRIST_TOOLS")
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "dev", "librist", "build", "tools")
		}
	}
	s := filepath.Join(dir, "ristsender")
	r := filepath.Join(dir, "ristreceiver")
	if !isFile(s) || !isFile(r) {
		return "", "", ""
	}
	return s, r, filepath.Dir(dir)
}

// ristrustExample locates a built ristrust example binary (sender/receiver).
// Honors $RISTRUST_DIR; otherwise falls back to ~/dev/ristrust. Returns "" when
// the binary is absent.
func ristrustExample(name string) string {
	dir := os.Getenv("RISTRUST_DIR")
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "dev", "ristrust")
		}
	}
	p := filepath.Join(dir, "target", "release", "examples", name)
	if !isFile(p) {
		return ""
	}
	return p
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// loaderEnv returns the dynamic-linker library-path environment assignment for
// the host OS — DYLD_LIBRARY_PATH on macOS, LD_LIBRARY_PATH elsewhere — so the
// spawned libRIST tools resolve their shared library on Linux CI too, not just
// the macOS dev box. Any existing value is preserved (dir is prepended).
func loaderEnv(dir string) string {
	key := "LD_LIBRARY_PATH"
	if runtime.GOOS == "darwin" {
		key = "DYLD_LIBRARY_PATH"
	}
	if cur := os.Getenv(key); cur != "" {
		return key + "=" + dir + string(os.PathListSeparator) + cur
	}
	return key + "=" + dir
}

// waitUDPBound blocks until 127.0.0.1:port is held by another process (our probe
// bind fails) or within elapses — replacing a fixed startup sleep so we never
// feed a subprocess before it is listening. Returns true if the port got bound.
func waitUDPBound(port int, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		if err != nil {
			return true // the port is held -> the subprocess bound it
		}
		_ = c.Close()
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

// drainUDP reads and discards datagrams until c is closed, so an output sink
// never applies backpressure to its writer.
func drainUDP(c *net.UDPConn) {
	buf := make([]byte, 2048)
	for {
		_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		if _, _, err := c.ReadFromUDP(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
	}
}

// killProc kills a subprocess and reaps it (errors ignored — it may already have
// exited).
func killProc(c *exec.Cmd) {
	if c == nil || c.Process == nil {
		return
	}
	_ = c.Process.Kill()
	_ = c.Wait()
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
