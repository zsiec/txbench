package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	irelay "github.com/zsiec/impair/relay"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iscn "github.com/zsiec/impair/scenario"
	istat "github.com/zsiec/impair/stat"
)

// moq-rs (the kixelated/moq Rust stack) is the SECOND Tier-2 MoQ subject — an
// independent implementation graded behind the same seeded impair relay as
// Prism, the way libRIST/ristrust sit beside ristgo in the RIST matrix.
//
// IMPORTANT — the interop axis: kixelated/moq speaks **moq-lite**, a
// forwards-compatible *subset* of the IETF moq-transport draft, NOT Prism's
// draft-15 wire format. The two do NOT directly interoperate (different control
// plane, different object framing), so this row does not point Prism's
// subscriber at moq-rs. Instead each stack runs its own end-to-end path through
// the relay: here moq-bench (the load generator) publishes AND subscribes peer
// broadcasts via a local moq-relay, and we route its QUIC/WebTransport datagrams
// through the impair relay and grade the subscriber-side group loss it reports.
// The protocol/draft skew is the point of a conformance matrix — flagged, not
// hidden (see the protocol check and the dashboard blurb).

// moqrsStats is the subscriber-side delivery moq-bench self-reports on its last
// periodic stats line. loss/recvGroups are moq-bench's OWN accounting (the
// opaque-SUT caveat applies — we corroborate with the relay's drop ledger).
type moqrsStats struct {
	connections   int
	subscriptions int
	recvGroups    int
	lostGroups    int
	lossPct       float64
	recvMbps      float64
	sendMbps      float64
	relayDropped  uint64
	err           string
}

const (
	moqrsDur        = "12s" // subscriber run window (QUIC startup is a small fraction)
	moqrsReps       = 3     // bootstrap-CI reps (Tier-2 is distribution-reproducible)
	moqrsBroadcasts = "2"   // publisher tracks; subscriber pulls all of them
	moqrsFPS        = "30"
	// Deliberately LOW bitrate (~0.3 Mbps total) to isolate the impairment's
	// effect on delivery. This was originally forced by the OLD per-packet relay
	// datapath saturating at high bitrate (a 10 ms delay alone collapsed
	// throughput). The relay is now hardened (PLAN P0.f: timer-heap egress +
	// pooled buffers, self-overhead <3%), so a higher, Prism-comparable bitrate is
	// now viable — re-tuning this for a fairer head-to-head is a tracked follow-on.
	// ~2.7 groups/sec/track keeps the group count usable for loss %.
	moqrsFrameSize = "600"
	moqrsGroupSize = "10"
)

// runMoQRS runs the moq-rs (moq-lite) glass-to-glass matrix: a real moq-relay
// fans out moq-bench's broadcasts, and the bench's subscriber half pulls them
// back THROUGH the impair relay under the same downlink-loss gradient Prism
// faces. moq-rs is an opaque Tier-2 subject — we grade the group loss it reports.
func runMoQRS(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	relayBin, benchBin, ok := moqrsBinaries()
	if !ok {
		r := ires.Result{Lib: "moq-rs", Scenario: "clean",
			Checks: []ires.Check{{Name: "available", Verdict: ires.Unsupported,
				Detail: "kixelated/moq not built; set $MOQ_RS_DIR to a dir with moq-relay + moq-bench (cargo build -p moq-relay -p moq-bench)"}}}
		return writeMoQRSMatrix(outDir, []ires.Result{r})
	}

	var results []ires.Result
	var baseline moqrsStats
	emit := func(r ires.Result) {
		results = append(results, r)
		fmt.Printf("%-10s %-16s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	for si, s := range moqrsScenarios() {
		reps := make([]moqrsStats, 0, moqrsReps)
		for i := 0; i < moqrsReps; i++ {
			reps = append(reps, runMoQRSCell(relayBin, benchBin, s.sc))
		}
		if si == 0 {
			baseline = reps[0]
		}
		worst := gradeMoQRS(s.name, reps[0], baseline)
		var samples []float64
		for _, st := range reps {
			if st.err == "" && baseline.recvGroups > 0 {
				samples = append(samples, 100*float64(st.recvGroups)/float64(baseline.recvGroups))
			}
		}
		for _, st := range reps[1:] {
			if r := gradeMoQRS(s.name, st, baseline); r.Verdict() > worst.Verdict() {
				worst = r
			}
		}
		if len(samples) >= 2 && worst.Metrics != nil {
			ci := istat.BootstrapMeanCI(samples, 0.025, 2000, 1)
			worst.Metrics["deliveredPctMean"] = round2(ci.Mean)
			worst.Metrics["deliveredPctLo"] = round2(ci.Lo)
			worst.Metrics["deliveredPctHi"] = round2(ci.Hi)
			worst.Metrics["reps"] = float64(len(reps))
		}
		emit(worst)
	}
	return writeMoQRSMatrix(outDir, results)
}

// moqrsScenarios are the four shared, named downlink profiles (same impairment
// levels as the Prism row, so the IMPAIRMENT is comparable) plus a deliberately
// brutal negative control. NOTE: the moq-rs row runs at a deliberately LOW
// bitrate (~0.3 Mbps, see moqrsFrameSize) to stay under the naive relay's
// throughput limit (PLAN P0.f), whereas the Prism row carries ~4 Mbps of real
// video — so the two rows' ABSOLUTE severities are NOT a head-to-head; each is
// read against its OWN clean baseline. At this bitrate moq-lite's QUIC recovery
// repairs all four published profiles; downlink-severe (the negative control)
// MUST fail, proving the grader bites rather than rubber-stamping green.
func moqrsScenarios() []struct {
	name string
	sc   iscn.Scenario
} {
	out := moqScenarios()
	// Negative control: 40% downlink loss + 40 ms — well past what QUIC recovery
	// can repair inside the live window, so throughput collapses. MUST FAIL.
	out = append(out, struct {
		name string
		sc   iscn.Scenario
	}{"downlink-severe", iscn.Scenario{Name: "downlink-severe", Seed: 1,
		S2C: []iscn.Stage{{Loss: &iscn.LossParams{P: 0.40}}, {Delay: &iscn.DelayParams{BaseMs: 40}}}}})
	return out
}

// runMoQRSCell runs one glass-to-glass cell with a fresh moq-relay (full
// isolation — no cross-cell state). A PUBLISHER bench connects directly (clean)
// and publishes moqrsBroadcasts tracks; a SUBSCRIBER bench pulls them all back
// over a SINGLE QUIC connection THROUGH the impair relay. Only the subscriber's
// downlink is impaired (S2C = moq-relay->subscriber), so the relay always has
// media to fan out and the impaired flow is one unambiguous connection — exactly
// the Prism row's discipline (publisher direct, one subscriber through the relay).
func runMoQRSCell(relayBin, benchBin string, sc iscn.Scenario) moqrsStats {
	// Fresh relay: QUIC on a UDP port, HTTP/WS fallback on a separate TCP port.
	quicPort, err := freeUDPPort()
	if err != nil {
		return moqrsStats{err: "port: " + err.Error()}
	}
	webPort, err := freeTCPPort()
	if err != nil {
		return moqrsStats{err: "port: " + err.Error()}
	}
	relayQUIC := fmt.Sprintf("127.0.0.1:%d", quicPort)
	cfg, err := writeMoQRSRelayConfig(relayQUIC, webPort)
	if err != nil {
		return moqrsStats{err: "cfg: " + err.Error()}
	}
	defer os.Remove(cfg)

	relay := exec.Command(relayBin, cfg)
	relay.Env = append(os.Environ(), "RUST_LOG=error")
	if err := relay.Start(); err != nil {
		return moqrsStats{err: "moq-relay start: " + err.Error()}
	}
	defer killProc(relay)
	if !waitUDPBound(quicPort, 8*time.Second) {
		return moqrsStats{err: "moq-relay never bound"}
	}
	time.Sleep(700 * time.Millisecond) // settle HTTP/3 + announce machinery

	// Publisher: direct, clean, runs until we kill it (outlasts the subscriber).
	pub := exec.Command(benchBin,
		"--url", "https://"+relayQUIC,
		"--tls-disable-verify", "--name", "bench",
		"--connections", "1", "--broadcasts", moqrsBroadcasts, "--subscribe", "0",
		"--fps", moqrsFPS, "--frame-size", moqrsFrameSize, "--group-size", moqrsGroupSize,
		"--startup", "200ms", "--report", "5s",
	)
	pub.Env = append(os.Environ(), "RUST_LOG=error", "NO_COLOR=1")
	if err := pub.Start(); err != nil {
		return moqrsStats{err: "publisher start: " + err.Error()}
	}
	defer killProc(pub)
	time.Sleep(1500 * time.Millisecond) // let the publisher announce + fill a GOP cache

	// Impair relay carries the subscriber's single QUIC connection; S2C stages
	// impair moq-relay->subscriber delivery, the uplink/ACK path stays clean.
	eng, err := iscn.Build(sc)
	if err != nil {
		return moqrsStats{err: "build: " + err.Error()}
	}
	rl, err := irelay.New(eng, relayQUIC, nil)
	if err != nil {
		return moqrsStats{err: "relay: " + err.Error()}
	}
	defer rl.Close()

	sub := exec.Command(benchBin,
		"--url", "https://"+rl.Addr(),
		"--tls-disable-verify", "--name", "bench",
		"--connections", "1", "--broadcasts", "0", "--subscribe", moqrsBroadcasts,
		"--fps", moqrsFPS, "--frame-size", moqrsFrameSize, "--group-size", moqrsGroupSize,
		"--startup", "500ms", "--duration", moqrsDur, "--report", "2s",
	)
	sub.Env = append(os.Environ(), "RUST_LOG=moq_bench=info,error", "NO_COLOR=1")
	out, err := sub.CombinedOutput()
	st := parseMoQRSStats(string(out))
	st.relayDropped = rl.Stats().Dropped
	if st.err != "" && err != nil {
		st.err = "moq-sub: " + err.Error()
	}
	return st
}

var moqrsStatRe = regexp.MustCompile(`\x1b\[[0-9;]*m`) // strip ANSI even with NO_COLOR

// parseMoQRSStats extracts the LAST "stats" line moq-bench logged (cumulative
// recv_groups / lost_groups / loss%, plus throughput) and tolerates ANSI codes.
func parseMoQRSStats(out string) moqrsStats {
	clean := moqrsStatRe.ReplaceAllString(out, "")
	var st moqrsStats
	found := false
	field := func(line, key string) (string, bool) {
		re := regexp.MustCompile(regexp.QuoteMeta(key) + `=([0-9.]+)`)
		if m := re.FindStringSubmatch(line); m != nil {
			return m[1], true
		}
		return "", false
	}
	for _, line := range strings.Split(clean, "\n") {
		if !strings.Contains(line, "stats") || !strings.Contains(line, "recv_groups=") {
			continue
		}
		found = true
		if v, ok := field(line, "connections"); ok {
			st.connections = atoiSafe(v)
		}
		if v, ok := field(line, "subscriptions"); ok {
			st.subscriptions = atoiSafe(v)
		}
		if v, ok := field(line, "recv_groups"); ok {
			st.recvGroups = atoiSafe(v)
		}
		if v, ok := field(line, "lost_groups"); ok {
			st.lostGroups = atoiSafe(v)
		}
		if v, ok := field(line, "loss"); ok {
			st.lossPct, _ = strconv.ParseFloat(v, 64)
		}
		if v, ok := field(line, "recv_mbps"); ok {
			st.recvMbps, _ = strconv.ParseFloat(v, 64)
		}
		if v, ok := field(line, "send_mbps"); ok {
			st.sendMbps, _ = strconv.ParseFloat(v, 64)
		}
	}
	if !found {
		st.err = "no moq-bench stats line"
	}
	return st
}

// gradeMoQRS turns the bench's subscriber-side delivery into a Tier-2 verdict,
// relative to the clean baseline. The primary QoE signal is throughput retention
// (recvGroups vs the clean baseline) — the same yardstick the Prism row uses —
// because moq-bench's own `loss%` only counts gaps within already-settled
// sequence spans and so reads ~0% when the subscriber simply falls far behind.
// `loss%` is kept as a secondary signal: a high value is independent proof that
// groups were definitively skipped.
func gradeMoQRS(name string, st, base moqrsStats) ires.Result {
	res := ires.Result{Lib: "moq-rs", Scenario: name}
	if st.err != "" {
		res.Err = st.err
		return res
	}
	deliveredPct := 100.0
	if base.recvGroups > 0 {
		deliveredPct = 100 * float64(st.recvGroups) / float64(base.recvGroups)
	}
	res.Metrics = map[string]float64{
		// draft-evens-moq-bench-aligned vocabulary, from moq-bench's own counters.
		"groupsReceived": float64(st.recvGroups),
		"groupsLost":     float64(st.lostGroups),
		"lossPct":        round2(st.lossPct),
		"deliveredPct":   round2(deliveredPct),
		"recvMbps":       round2(st.recvMbps),
		"sendMbps":       round2(st.sendMbps),
		"subscriptions":  float64(st.subscriptions),
		"connections":    float64(st.connections),
		"relayDropped":   float64(st.relayDropped),
	}
	res.Checks = []ires.Check{
		moqrsProtocolNote(),
		moqrsSession(st),
		moqrsMediaFlowed(st),
		moqrsGroupDelivery(name, st, base.recvGroups, deliveredPct),
		moqrsGroupLoss(name, st),
	}
	return res
}

// moqrsProtocolNote records the interop axis on every row: moq-lite is a subset
// of IETF moq-transport and is NOT wire-compatible with Prism's draft-15. PASS
// (informational) — it does not worsen the worst-of verdict, it documents.
func moqrsProtocolNote() ires.Check {
	return ires.Check{Name: "protocol", Verdict: ires.Pass,
		Detail: "moq-lite (forwards-compatible subset of IETF moq-transport) — NOT wire-compatible with Prism draft-15; each stack runs end-to-end through the same seeded relay (interop axis, not a bug)"}
}

// moqrsSession: did the QUIC/WebTransport sessions survive the impaired path?
func moqrsSession(st moqrsStats) ires.Check {
	c := ires.Check{Name: "session-established"}
	if st.connections > 0 {
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("%d QUIC session(s), %d subscription(s) up through the impaired path", st.connections, st.subscriptions)
	} else {
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("no session established (%d relay drops stalled the WebTransport handshake)", st.relayDropped)
	}
	return c
}

// moqrsMediaFlowed: did any group arrive glass-to-glass?
func moqrsMediaFlowed(st moqrsStats) ires.Check {
	c := ires.Check{Name: "media-flowed"}
	if st.recvGroups > 0 {
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("%d group(s) received glass-to-glass (%.1f Mbps)", st.recvGroups, st.recvMbps)
	} else {
		c.Verdict = ires.Fail
		c.Detail = "no groups survived the impaired QUIC path"
	}
	return c
}

// moqrsGroupDelivery grades subscriber group THROUGHPUT against the clean
// baseline (recvGroups retention) — the primary QoE signal. moq-lite rides QUIC,
// so moderate downlink loss is recovered (throughput holds, latency rises) while
// severe/bursty loss starves the subscriber. Thresholds match the Prism row
// (>=60 PASS, >=20 WARN) so the two MoQ implementations are read on one yardstick.
func moqrsGroupDelivery(name string, st moqrsStats, baseGroups int, deliveredPct float64) ires.Check {
	c := ires.Check{Name: "group-delivery"}
	if name == "clean" || baseGroups == 0 {
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("baseline: %d groups received, %.1f Mbps", st.recvGroups, st.recvMbps)
		return c
	}
	switch {
	case deliveredPct >= 60:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("throughput held: %.0f%% of baseline groups (%d recv, %.1f Mbps) under %d relay drops", deliveredPct, st.recvGroups, st.recvMbps, st.relayDropped)
	case deliveredPct >= 20:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("degraded but survived: %.0f%% of baseline groups (%d recv) under %d relay drops", deliveredPct, st.recvGroups, st.relayDropped)
	default:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("collapsed: only %.0f%% of baseline groups (%d recv) under %d relay drops", deliveredPct, st.recvGroups, st.relayDropped)
	}
	return c
}

// moqrsGroupLoss is the secondary signal: moq-bench's own count of groups
// definitively skipped within settled sequence spans. Low even when throughput
// is starved (the subscriber falls behind without registering gaps), but a high
// value is independent proof of dropped groups.
func moqrsGroupLoss(name string, st moqrsStats) ires.Check {
	c := ires.Check{Name: "group-loss"}
	switch {
	case name == "clean" || st.lossPct <= 5:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("%.1f%% of settled groups skipped (%d lost)", st.lossPct, st.lostGroups)
	case st.lossPct <= 30:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("%.1f%% of settled groups skipped (%d lost) — visible gaps", st.lossPct, st.lostGroups)
	default:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("%.1f%% of settled groups skipped (%d lost) — broken decode", st.lossPct, st.lostGroups)
	}
	return c
}

// moqrsBinaries locates moq-relay + moq-bench from $MOQ_RS_DIR or the default
// kixelated/moq debug target.
func moqrsBinaries() (relay, bench string, ok bool) {
	dir := os.Getenv("MOQ_RS_DIR")
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "dev", "moq", "target", "debug")
		}
	}
	relay = filepath.Join(dir, "moq-relay")
	bench = filepath.Join(dir, "moq-bench")
	return relay, bench, isFile(relay) && isFile(bench)
}

// writeMoQRSRelayConfig writes a minimal anonymous-access localhost relay config
// (QUIC on quicAddr, HTTP/WS fallback on a separate TCP port, no stats broadcast
// so the only announcements are the bench's own peer broadcasts).
func writeMoQRSRelayConfig(quicAddr string, webPort int) (string, error) {
	cfg := fmt.Sprintf(`[server]
listen = %q
tls.generate = ["localhost"]

[web.http]
listen = "127.0.0.1:%d"

[auth]
public = ""
`, quicAddr, webPort)
	f := filepath.Join(os.TempDir(), "tw-moqrs-relay.toml")
	return f, os.WriteFile(f, []byte(cfg), 0o644)
}

func writeMoQRSMatrix(outDir string, results []ires.Result) error {
	m := ires.NewMatrix("Impair/Transit-WPT — MoQ glass-to-glass (moq-rs / moq-lite)", time.Now().UTC().Format(time.RFC3339), results)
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

func atoiSafe(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func freeTCPPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
