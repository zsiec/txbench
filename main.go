package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"sort"
	"sync"
	"time"
)

// scenario is a library-agnostic workload + network condition. Each scenario is
// run against every transport that supports it.
type scenario struct {
	group   string
	name    string
	enc     string // none, ctr-128/192/256, gcm-128/256
	mode    string // live | file
	fec     bool
	payload int
	latency time.Duration
	maxBW   int64 // 0 = uncapped (libs differ; see adapters)
	// LIVE per-impl knobs (0/false = library default; unused by the matrix).
	fc           int     // SRT flow-control window in packets
	lossMaxTTL   int     // SRT reorder tolerance in packets
	nakReportOff bool    // SRT: disable periodic NAK report (srtgo only; gosrt locks it on)
	offered      float64 // offered load Mbps; 0 = unpaced (max)
	durSec       float64 // paced runs: target transfer seconds (sets total bytes)
	fixedMB      int     // unpaced runs: total MB to transfer
	im           impairment
}

func (s scenario) totalBytes() int64 {
	if s.offered > 0 {
		return int64(s.offered * 1e6 / 8 * s.durSec)
	}
	return int64(s.fixedMB) * 1024 * 1024
}

type result struct {
	lib        string
	sc         scenario
	skipped    bool
	skipReason string
	err        string

	sentMsgs, recvUniq int
	corrupt            int
	sentBytes          uint64
	recvBytes          uint64
	goodputMbps        float64
	deliveryPct        float64
	lat                latencyStats
	res                resourceDelta
	cpuPerGB           float64 // CPU-seconds per GB delivered
	allocMBPerGB       float64 // MB allocated per GB delivered
	mallocsPerGB       float64
	gc                 uint32
	ns                 netStats // merged sender/receiver library stats

	// Realized loss the relay actually produced (0 when no relay ran). Reported by
	// the Gilbert-Elliott sweep so the table is self-documenting.
	relayLossFrac  float64
	relayMeanBurst float64
}

// ---------- receiver state ----------

type rxState struct {
	mu          sync.Mutex
	msgs        int
	bytes       uint64
	first, last time.Time
	lats        []time.Duration
	seen        []bool
	uniq        int
	corrupt     int
}

func (rx *rxState) record(b []byte, now, base time.Time, mode string) {
	rx.mu.Lock()
	if rx.first.IsZero() {
		rx.first = now
	}
	rx.last = now
	rx.bytes += uint64(len(b))
	rx.msgs++
	if mode == "live" && len(b) >= 16 {
		off := binary.BigEndian.Uint64(b[0:8])
		seq := binary.BigEndian.Uint32(b[8:12])
		// Content integrity: the body must match the header seq, else the bytes
		// are corrupt/stale (the signature of an unsafe buffer-pool reuse).
		if binary.BigEndian.Uint32(b[12:16]) != seq || b[len(b)-1] != byte(int(seq)*131+7) {
			rx.corrupt++
		}
		lat := now.Sub(base) - time.Duration(off)
		if lat > 0 && lat < 30*time.Second {
			rx.lats = append(rx.lats, lat)
		}
		if int(seq) < len(rx.seen) && !rx.seen[seq] {
			rx.seen[seq] = true
			rx.uniq++
		}
	}
	rx.mu.Unlock()
}

func (rx *rxState) progress(mode string, expected int64) int64 {
	rx.mu.Lock()
	defer rx.mu.Unlock()
	if mode == "live" {
		return int64(rx.uniq)
	}
	return int64(rx.bytes)
}

// ---------- driver ----------

func runOne(t transport, sc scenario) result {
	r := result{lib: t.name(), sc: sc}
	if ok, why := t.supports(sc); !ok {
		r.skipped = true
		r.skipReason = why
		return r
	}

	total := sc.totalBytes()
	expectedN := int(total / int64(sc.payload))
	if expectedN < 1 {
		expectedN = 1
	}

	// Listener binds first so we know its address.
	ln, err := t.listen("127.0.0.1:0", sc)
	if err != nil {
		r.err = "listen: " + err.Error()
		return r
	}
	defer ln.Close()

	dialTarget := ln.addr()
	var rl *relay
	if !sc.im.none() {
		rl, err = newRelay(ln.addr(), sc.im, 0xC0FFEE)
		if err != nil {
			r.err = "relay: " + err.Error()
			return r
		}
		dialTarget = rl.addr()
		defer rl.close()
	}

	base := time.Now()
	rx := &rxState{
		lats: make([]time.Duration, 0, expectedN+8),
		seen: make([]bool, expectedN+8),
	}
	connCh := make(chan benchConn, 1)
	rxErrCh := make(chan error, 1)

	// Receiver goroutine: Accept then Read until the connection is closed.
	go func() {
		conn, err := ln.accept()
		if err != nil {
			rxErrCh <- err
			return
		}
		connCh <- conn
		buf := make([]byte, sc.payload*2+64)
		for {
			n, err := conn.Read(buf)
			now := time.Now()
			if n > 0 {
				rx.record(buf[:n], now, base, sc.mode)
			}
			if err != nil {
				return
			}
		}
	}()

	// Dial with a short retry against the listener/handshake race.
	var sender benchConn
	deadline := time.Now().Add(5 * time.Second)
	for {
		sender, err = t.dial(dialTarget, sc)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			r.err = "dial: " + err.Error()
			return r
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Wait for the receiver to accept (so the path is fully established).
	var rxConn benchConn
	select {
	case rxConn = <-connCh:
	case err := <-rxErrCh:
		r.err = "accept: " + err.Error()
		_ = sender.Close()
		return r
	case <-time.After(8 * time.Second):
		r.err = "accept timeout"
		_ = sender.Close()
		return r
	}

	// ---- measured window ----
	runtime.GC()
	startRes := snapResources()

	msg := make([]byte, sc.payload)
	for i := 12; i < len(msg); i++ {
		msg[i] = byte(i)
	}
	rate := sc.offered * 1e6 / 8 // bytes/sec
	sendStart := time.Now()
	var sentBytes uint64
	sent := 0
	for i := 0; i < expectedN; i++ {
		if sc.offered > 0 {
			ideal := time.Duration(float64(sentBytes) / rate * float64(time.Second))
			if d := time.Until(sendStart.Add(ideal)); d > 0 {
				time.Sleep(d)
			}
		}
		binary.BigEndian.PutUint64(msg[0:8], uint64(time.Since(base)))
		binary.BigEndian.PutUint32(msg[8:12], uint32(i))
		// seq-derived content marks so a pooling bug (right length, wrong/stale
		// bytes) is detectable: echo seq at [12:16] and a checksum in the last byte.
		binary.BigEndian.PutUint32(msg[12:16], uint32(i))
		msg[len(msg)-1] = byte(i*131 + 7)
		if _, err := sender.Write(msg); err != nil {
			break
		}
		sent++
		sentBytes += uint64(len(msg))
	}

	// Drain: wait for retransmit/FEC/TSBPD to settle. Clean runs break early on
	// completion; impaired runs wait a fixed window since not all will arrive.
	drain := 3*time.Second + 2*sc.im.delay
	dDeadline := time.Now().Add(drain)
	for time.Now().Before(dDeadline) {
		if sc.im.none() && rx.progress(sc.mode, total) >= int64(expectedN) {
			break
		}
		if sc.mode == "file" && rx.progress(sc.mode, total) >= total {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Snapshot library stats before tearing anything down.
	sStats := sender.stats()
	rStats := rxConn.stats()
	endRes := snapResources()

	time.Sleep(150 * time.Millisecond) // let gosrt flush (no linger) before close
	_ = sender.Close()
	_ = rxConn.Close()

	// ---- compute ----
	rx.mu.Lock()
	r.recvBytes = rx.bytes
	r.recvUniq = rx.uniq
	r.corrupt = rx.corrupt
	if sc.mode != "live" {
		r.recvUniq = int(rx.bytes / uint64(sc.payload))
	}
	window := rx.last.Sub(rx.first)
	lats := append([]time.Duration(nil), rx.lats...)
	rx.mu.Unlock()

	r.sentMsgs = sent
	r.sentBytes = sentBytes
	r.goodputMbps = mbps(r.recvBytes, window)
	if sent > 0 {
		r.deliveryPct = 100 * float64(r.recvUniq) / float64(sent)
	}
	if r.deliveryPct > 100 {
		r.deliveryPct = 100
	}
	r.lat = summarizeLatencies(lats)
	r.res = endRes.since(startRes)
	r.cpuPerGB = r.res.cpu.Seconds() / (float64(r.recvBytes)/1e9 + 1e-12)
	r.allocMBPerGB = (float64(r.res.allocByte) / 1e6) / (float64(r.recvBytes)/1e9 + 1e-12)
	r.mallocsPerGB = perGB(r.res.mallocs, r.recvBytes)
	r.gc = r.res.gcCycles
	// Realized relay loss (bursty or i.i.d.), so the GE sweep can self-document.
	if rl != nil {
		r.relayLossFrac, r.relayMeanBurst = rl.lossStats()
	}
	// Merge stats: take sender's tx counters + receiver's rx/loss/FEC counters.
	r.ns = netStats{
		bytesSent:    sStats.bytesSent,
		bytesRecv:    rStats.bytesRecv,
		retransmits:  sStats.retransmits,
		recvLoss:     rStats.recvLoss,
		recvDropped:  rStats.recvDropped,
		fecRecovered: rStats.fecRecovered,
		fecExtraSent: sStats.fecExtraSent,
		rttMS:        sStats.rttMS,
	}
	return r
}

// median goodput / latency across repetitions, returning the rep whose goodput is
// the median (so its associated metrics travel together).
func medianResult(reps []result) result {
	valid := reps[:0:0]
	for _, r := range reps {
		if r.err == "" && !r.skipped {
			valid = append(valid, r)
		}
	}
	if len(valid) == 0 {
		return reps[0]
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].goodputMbps < valid[j].goodputMbps })
	return valid[len(valid)/2]
}

func main() {
	quick := flag.Bool("quick", false, "tiny smoke matrix, 1 rep")
	reps := flag.Int("reps", 2, "repetitions per cell (median reported)")
	csvPath := flag.String("csv", "results.csv", "CSV output path")
	prof := flag.String("prof", "", "CPU+mem profile one library on a sustained scenario (gosrt|srtgo)")
	recovery := flag.Bool("recovery", false, "run only the loss-recovery latency-budget experiment")
	transitOut := flag.String("transit", "", "run the Impair/Transit-WPT SRT conformance matrix; write artifacts to this dir")
	transitReps := flag.Int("transit-reps", 3, "repetitions per Tier-2 cell (bootstrap CI on delivery)")
	ristOut := flag.String("rist", "", "run the Impair/Transit-WPT RIST conformance matrix; write artifacts to this dir")
	bondOut := flag.String("bond", "", "run the Impair/Transit-WPT RIST 2022-7 bonding matrix; write artifacts to this dir")
	fecOut := flag.String("fec", "", "run the Impair/Transit-WPT RIST 2022-1 FEC matrix; write artifacts to this dir")
	tier1Out := flag.String("rist-tier1", "", "run the Impair/Transit-WPT bit-deterministic RIST Tier-1 matrix; write artifacts to this dir")
	dashOut := flag.String("dashboard", "", "aggregate the committed matrix.json artifacts into a unified Signal Bench dashboard.html in this dir")
	consoleAddr := flag.String("console", "", "serve THE BENCH — the unified console (grid + cell + live + theater + compose + run as modes of one desk) on this address (e.g. :8200); reads/writes artifacts under -cockpit-data")
	cockpitAddr := flag.String("cockpit", "", "serve the Signal Bench dashboard as a live cockpit (launch matrix runs from the browser) on this address (e.g. :8102); reads/writes artifacts under -cockpit-data")
	cockpitData := flag.String("cockpit-data", "testdata", "artifact dir the cockpit reads matrices from and writes runs to")
	builderAddr := flag.String("builder", "", "start the Scenario Composer authoring server on this address (e.g. :8099)")
	liveAddr := flag.String("live", "", "start the Live Control console (real gosrt through a swappable relay) on this address (e.g. :8100)")
	moqLiveAddr := flag.String("moqlive", "", "start the MoQ Live Control console (real Prism MoQ glass-to-glass through a swappable relay) on this address (e.g. :8101)")
	moqPerfOut := flag.String("moqperf", "", "run the MoQ glass-to-glass perf bench (startup/throughput + relay-ledger wire-side OWD) and write perf.json to this dir")
	ristMainOut := flag.String("ristmain", "", "run the RIST Main profile matrix (GRE + DTLS through the relay); write artifacts to this dir")
	ristQoeOut := flag.String("ristqoe", "", "run the RIST glass-to-glass QoE matrix (RIST contribution -> Prism MoQ); write artifacts to this dir")
	playerAddr := flag.String("player", "", "serve Prism's WebCodecs player with the decoded picture flowing through the impair relay + a toxic overlay, on this address (e.g. :8103); needs Prism's web/dist built")
	moqFramesOut := flag.String("moqframes", "", "bake the per-cell 'what survived' filmstrip sidecar (frames.json) for the MoQ-Prism glass-to-glass matrix into this dir (dumps received video through the relay, decodes thumbnails with ffmpeg)")
	moqOut := flag.String("moq", "", "run the Impair/Transit-WPT MoQ glass-to-glass matrix (Prism over raw QUIC through the relay); write artifacts to this dir")
	moqrsOut := flag.String("moqrs", "", "run the Impair/Transit-WPT MoQ matrix for moq-rs/moq-lite (kixelated/moq behind the relay); write artifacts to this dir")
	survive := flag.Bool("survive", false, "run the heavy-loss survivability comparison (Loom coding vs SRT/RIST ARQ across escalating loss)")
	ge := flag.Bool("ge", false, "run the bursty-loss survivability sweep (Gilbert-Elliott: fixed mean loss, lengthening bursts)")
	lowlat := flag.Bool("lowlat", false, "run the tight-latency-budget comparison (Loom generation vs sliding profile vs ARQ)")
	flag.Parse()

	if *survive {
		reps := *reps
		if reps < 1 {
			reps = 3
		}
		runSurvive(reps)
		return
	}

	if *ge {
		reps := *reps
		if reps < 1 {
			reps = 3
		}
		runGilbertElliott(reps)
		return
	}

	if *lowlat {
		reps := *reps
		if reps < 1 {
			reps = 3
		}
		runLowLatency(reps)
		return
	}

	if *ristOut != "" {
		if err := runRist(*ristOut, 1); err != nil {
			fmt.Fprintln(os.Stderr, "rist:", err)
			os.Exit(1)
		}
		return
	}

	if *bondOut != "" {
		if err := runBond(*bondOut, 1); err != nil {
			fmt.Fprintln(os.Stderr, "bond:", err)
			os.Exit(1)
		}
		return
	}

	if *fecOut != "" {
		if err := runFEC(*fecOut, 1); err != nil {
			fmt.Fprintln(os.Stderr, "fec:", err)
			os.Exit(1)
		}
		return
	}

	if *tier1Out != "" {
		if err := runRistTier1(*tier1Out); err != nil {
			fmt.Fprintln(os.Stderr, "rist-tier1:", err)
			os.Exit(1)
		}
		return
	}

	if *dashOut != "" {
		if err := runDashboard(*dashOut); err != nil {
			fmt.Fprintln(os.Stderr, "dashboard:", err)
			os.Exit(1)
		}
		return
	}

	if *builderAddr != "" {
		if err := runBuilder(*builderAddr); err != nil {
			fmt.Fprintln(os.Stderr, "builder:", err)
			os.Exit(1)
		}
		return
	}

	if *liveAddr != "" {
		if err := runLive(*liveAddr); err != nil {
			fmt.Fprintln(os.Stderr, "live:", err)
			os.Exit(1)
		}
		return
	}

	if *moqFramesOut != "" {
		if err := runMoQFrames(*moqFramesOut); err != nil {
			fmt.Fprintln(os.Stderr, "moqframes:", err)
			os.Exit(1)
		}
		return
	}

	if *moqOut != "" {
		if err := runMoQ(*moqOut); err != nil {
			fmt.Fprintln(os.Stderr, "moq:", err)
			os.Exit(1)
		}
		return
	}

	if *moqrsOut != "" {
		if err := runMoQRS(*moqrsOut); err != nil {
			fmt.Fprintln(os.Stderr, "moqrs:", err)
			os.Exit(1)
		}
		return
	}

	if *moqLiveAddr != "" {
		if err := runMoQLive(*moqLiveAddr); err != nil {
			fmt.Fprintln(os.Stderr, "moqlive:", err)
			os.Exit(1)
		}
		return
	}

	if *moqPerfOut != "" {
		if err := runMoQPerf(*moqPerfOut); err != nil {
			fmt.Fprintln(os.Stderr, "moqperf:", err)
			os.Exit(1)
		}
		return
	}

	if *ristMainOut != "" {
		if err := runRistMain(*ristMainOut); err != nil {
			fmt.Fprintln(os.Stderr, "ristmain:", err)
			os.Exit(1)
		}
		return
	}

	if *ristQoeOut != "" {
		if err := runRistQoE(*ristQoeOut); err != nil {
			fmt.Fprintln(os.Stderr, "ristqoe:", err)
			os.Exit(1)
		}
		return
	}

	if *consoleAddr != "" {
		if err := runConsole(*consoleAddr, *cockpitData); err != nil {
			fmt.Fprintln(os.Stderr, "console:", err)
			os.Exit(1)
		}
		return
	}

	if *cockpitAddr != "" {
		if err := runCockpit(*cockpitAddr, *cockpitData); err != nil {
			fmt.Fprintln(os.Stderr, "cockpit:", err)
			os.Exit(1)
		}
		return
	}

	if *playerAddr != "" {
		if err := runPlayer(*playerAddr); err != nil {
			fmt.Fprintln(os.Stderr, "player:", err)
			os.Exit(1)
		}
		return
	}

	runtime.GOMAXPROCS(runtime.NumCPU())
	runtime.MemProfileRate = 4096
	transports := []transport{gosrtTransport{}, srtgoTransport{}}

	if *transitOut != "" {
		if err := runTransit(*transitOut, *transitReps); err != nil {
			fmt.Fprintln(os.Stderr, "transit:", err)
			os.Exit(1)
		}
		return
	}

	if *prof != "" {
		runProfile(*prof)
		return
	}

	var scenarios []scenario
	if *recovery {
		*reps = 3
		scenarios = recoveryMatrix()
	} else if *quick {
		*reps = 1
		scenarios = []scenario{
			{group: "smoke", name: "live none @100Mbps", enc: "none", mode: "live", payload: 1316, latency: 120 * time.Millisecond, offered: 100, durSec: 2},
			{group: "smoke", name: "live gcm-256 @100Mbps", enc: "gcm-256", mode: "live", payload: 1316, latency: 120 * time.Millisecond, offered: 100, durSec: 2},
			{group: "smoke", name: "live none 3%loss+30ms", enc: "none", mode: "live", payload: 1316, latency: 120 * time.Millisecond, offered: 20, durSec: 2, im: impairment{lossPct: 0.03, delay: 30 * time.Millisecond}},
			{group: "smoke", name: "live+FEC 3%loss+30ms", enc: "none", mode: "live", fec: true, payload: 1316, latency: 120 * time.Millisecond, offered: 20, durSec: 2, im: impairment{lossPct: 0.03, delay: 30 * time.Millisecond}},
		}
	} else {
		scenarios = fullMatrix()
	}

	var all []result
	for _, sc := range scenarios {
		for _, t := range transports {
			cell := make([]result, 0, *reps)
			for rep := 0; rep < *reps; rep++ {
				cell = append(cell, runOne(t, sc))
				time.Sleep(250 * time.Millisecond) // settle between runs
			}
			res := medianResult(cell)
			all = append(all, res)
			fmt.Printf("%-9s | %-34s | %s\n", t.name(), sc.name, oneLine(res))
		}
	}

	writeReport(all)
	writeCSV(*csvPath, all)
	fmt.Printf("\nCSV written to %s\n", *csvPath)
}

func oneLine(r result) string {
	if r.skipped {
		return "skipped (" + r.skipReason + ")"
	}
	if r.err != "" {
		return "ERROR: " + r.err
	}
	s := fmt.Sprintf("goodput=%6.1f Mb/s  deliv=%5.1f%%  cpu/GB=%5.2fs  alloc/GB=%6.0fMB", r.goodputMbps, r.deliveryPct, r.cpuPerGB, r.allocMBPerGB)
	if r.corrupt > 0 {
		s += fmt.Sprintf("  ⚠CORRUPT=%d", r.corrupt)
	}
	if r.lat.count > 0 {
		s += fmt.Sprintf("  p50=%5.1fms p99=%5.1fms", float64(r.lat.p50)/float64(time.Millisecond), float64(r.lat.p99)/float64(time.Millisecond))
	}
	if r.ns.fecRecovered > 0 {
		s += fmt.Sprintf("  FECrecov=%d", r.ns.fecRecovered)
	}
	return s
}

// runProfile drives one library on a long, sustained, unencrypted live transfer
// with CPU+heap profiling active, isolating that library's per-packet pipeline.
func runProfile(lib string) {
	var t transport
	switch lib {
	case "gosrt":
		t = gosrtTransport{}
	case "srtgo":
		t = srtgoTransport{}
	default:
		fmt.Println("unknown lib:", lib)
		return
	}
	sc := scenario{group: "prof", name: "live none @500Mbps x20s", enc: "none", mode: "live",
		payload: 1316, latency: 120 * time.Millisecond, offered: 500, durSec: 20}

	cpuF, _ := os.Create("cpu_" + lib + ".prof")
	_ = pprof.StartCPUProfile(cpuF)
	r := runOne(t, sc)
	pprof.StopCPUProfile()
	cpuF.Close()

	memF, _ := os.Create("mem_" + lib + ".prof")
	runtime.GC()
	_ = pprof.WriteHeapProfile(memF)
	memF.Close()

	fmt.Printf("%-7s | %s\n", lib, oneLine(r))
	fmt.Printf("wrote cpu_%s.prof and mem_%s.prof\n", lib, lib)
}

// recoveryMatrix sweeps the TSBPD latency budget under fixed 5%% loss to expose
// the delivery-vs-latency trade-off and show srtgo can favor correctness (match
// gosrt's hardcoded ~1s completeness window) when given an equal budget.
func recoveryMatrix() []scenario {
	const P = 1316
	im := impairment{lossPct: 0.05, delay: 40 * time.Millisecond, jitter: 10 * time.Millisecond}
	var s []scenario
	for _, lat := range []time.Duration{80 * time.Millisecond, 250 * time.Millisecond, 1000 * time.Millisecond} {
		s = append(s, scenario{group: "Recovery budget", name: fmt.Sprintf("live ARQ lat=%dms", lat.Milliseconds()),
			enc: "none", mode: "live", payload: P, latency: lat, offered: 20, durSec: 6, im: im})
	}
	s = append(s, scenario{group: "Recovery budget", name: "live+FEC lat=80ms", enc: "none", mode: "live", fec: true,
		payload: P, latency: 80 * time.Millisecond, offered: 20, durSec: 6, im: im})
	s = append(s, scenario{group: "Recovery budget", name: "live+FEC lat=250ms", enc: "none", mode: "live", fec: true,
		payload: P, latency: 250 * time.Millisecond, offered: 20, durSec: 6, im: im})
	s = append(s, scenario{group: "Recovery budget", name: "file (lossless)", enc: "none", mode: "file",
		payload: P, latency: 250 * time.Millisecond, offered: 20, durSec: 6, im: im})
	return s
}

func fullMatrix() []scenario {
	const P = 1316
	const L = 120 * time.Millisecond
	var s []scenario

	// Group A — throughput & efficiency (clean, live), offered-rate sweep.
	for _, rate := range []float64{50, 200, 600} {
		s = append(s, scenario{group: "A. Throughput", name: fmt.Sprintf("live none @%.0fMbps", rate), enc: "none", mode: "live", payload: P, latency: L, offered: rate, durSec: 4})
	}
	// File-mode bulk ceiling (srtgo only), window-bound, unpaced.
	s = append(s, scenario{group: "A. Throughput", name: "file none (bulk, unpaced)", enc: "none", mode: "file", payload: P, latency: L, fixedMB: 256})

	// Group B — encryption sweep (clean, live, paced 100 Mbps).
	for _, enc := range []string{"none", "ctr-128", "ctr-192", "ctr-256", "gcm-128", "gcm-256"} {
		s = append(s, scenario{group: "B. Encryption", name: "live " + enc + " @100Mbps", enc: enc, mode: "live", payload: P, latency: L, offered: 100, durSec: 4})
	}

	// Group C — latency under load (clean, live, paced 20 Mbps).
	s = append(s, scenario{group: "C. Latency", name: "live none @20Mbps (lat=120ms)", enc: "none", mode: "live", payload: P, latency: L, offered: 20, durSec: 5})
	s = append(s, scenario{group: "C. Latency", name: "live none @20Mbps (lat=40ms)", enc: "none", mode: "live", payload: P, latency: 40 * time.Millisecond, offered: 20, durSec: 5})

	// Group D — loss recovery (impaired link, paced 20 Mbps, lat=80ms).
	im := impairment{lossPct: 0.05, delay: 40 * time.Millisecond, jitter: 10 * time.Millisecond}
	dl := 80 * time.Millisecond
	s = append(s, scenario{group: "D. Recovery", name: "live ARQ 5%loss+40ms", enc: "none", mode: "live", payload: P, latency: dl, offered: 20, durSec: 5, im: im})
	s = append(s, scenario{group: "D. Recovery", name: "live+FEC 5%loss+40ms", enc: "none", mode: "live", fec: true, payload: P, latency: dl, offered: 20, durSec: 5, im: im})
	s = append(s, scenario{group: "D. Recovery", name: "file 5%loss+40ms (lossless)", enc: "none", mode: "file", payload: P, latency: dl, offered: 20, durSec: 5, im: im})

	return s
}

func writeCSV(path string, all []result) {
	f, err := os.Create(path)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, "group,scenario,lib,supported,goodput_mbps,delivery_pct,cpu_s_per_gb,alloc_mb_per_gb,mallocs_per_gb,gc,p50_ms,p99_ms,max_ms,retrans,recv_loss,recv_dropped,fec_recovered,rtt_ms")
	for _, r := range all {
		sup := "yes"
		if r.skipped {
			sup = "no(" + r.skipReason + ")"
		}
		ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
		fmt.Fprintf(f, "%q,%q,%s,%s,%.2f,%.2f,%.3f,%.0f,%.0f,%d,%.2f,%.2f,%.2f,%d,%d,%d,%d,%.2f\n",
			r.sc.group, r.sc.name, r.lib, sup, r.goodputMbps, r.deliveryPct, r.cpuPerGB, r.allocMBPerGB, r.mallocsPerGB, r.gc,
			ms(r.lat.p50), ms(r.lat.p99), ms(r.lat.max), r.ns.retransmits, r.ns.recvLoss, r.ns.recvDropped, r.ns.fecRecovered, r.ns.rttMS)
	}
}

func writeReport(all []result) {
	fmt.Println("\n\n================ REPORT ================")
	groups := []string{}
	seen := map[string]bool{}
	for _, r := range all {
		if !seen[r.sc.group] {
			seen[r.sc.group] = true
			groups = append(groups, r.sc.group)
		}
	}
	for _, g := range groups {
		fmt.Printf("\n## %s\n", g)
		fmt.Printf("%-30s %-7s %10s %8s %8s %9s %8s %8s %8s\n", "scenario", "lib", "goodput", "deliv%", "cpu/GB", "alloc/GB", "p50ms", "p99ms", "FECrec")
		for _, r := range all {
			if r.sc.group != g {
				continue
			}
			if r.skipped {
				fmt.Printf("%-30s %-7s %10s\n", r.sc.name, r.lib, "n/a ("+r.skipReason+")")
				continue
			}
			if r.err != "" {
				fmt.Printf("%-30s %-7s %10s\n", r.sc.name, r.lib, "ERR "+r.err)
				continue
			}
			ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
			fmt.Printf("%-30s %-7s %9.1f %7.1f %7.2fs %7.0fMB %8.1f %8.1f %8d\n",
				r.sc.name, r.lib, r.goodputMbps, r.deliveryPct, r.cpuPerGB, r.allocMBPerGB, ms(r.lat.p50), ms(r.lat.p99), r.ns.fecRecovered)
		}
	}
}
