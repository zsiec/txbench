package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	iengine "github.com/zsiec/impair/engine"
	irelay "github.com/zsiec/impair/relay"
	iristrelay "github.com/zsiec/impair/ristrelay"
	iscn "github.com/zsiec/impair/scenario"
	"github.com/zsiec/ristgo"
)

// The LIVE console runs an IMPAIRED CONTRIBUTION leg and hands Prism the recovered
// MPEG-TS over stdin (Prism is a protocol-agnostic sink). The selectable
// contribution protocol runs the first mile through the live-tunable relay:
//
//	file -> [proto sender] -> [impaired relay] -> [proto receiver] -> Prism stdin
//
// SRT uses gosrt (the generic single-flow relay); RIST uses ristgo (the even/odd
// relay). Both impair C2S (the forward media) so the ARQ return path stays clean.

// liveImpls are the selectable LIVE implementations. The PROTOCOL sets the
// impaired leg/topology (SRT/RIST stress the contribution first mile, MoQ the
// delivery downlink); the IMPLEMENTATION provides the transport that runs it. So
// you can watch, e.g., gosrt vs srtgo defend the identical SRT contribution —
// the watchable version of the GRID's per-implementation grading.
var liveImpls = []struct{ key, label, proto string }{
	{"gosrt", "gosrt", "srt"},
	{"srtgo", "srtgo", "srt"},
	{"libsrt", "libsrt", "srt"},
	{"srtrust", "srtrust", "srt"},
	{"ristgo", "ristgo", "rist"},
	{"librist", "librist", "rist"},
	{"ristrust", "ristrust", "rist"},
	{"prism", "Prism", "moq"},
}

func implProto(key string) string {
	for _, m := range liveImpls {
		if m.key == key {
			return m.proto
		}
	}
	return "srt"
}

func validImpl(key string) bool {
	for _, m := range liveImpls {
		if m.key == key {
			return true
		}
	}
	return false
}

// contribLabel is the protocol family label (the HUD's protocol).
func contribLabel(proto string) string {
	switch proto {
	case "rist":
		return "RIST"
	case "moq":
		return "MoQ"
	default:
		return "SRT"
	}
}

// contribLeg is the impaired leg ("contribution"|"delivery") for proto.
func contribLeg(proto string) string {
	if proto == "moq" {
		return "delivery"
	}
	return "contribution"
}

// srtTransport is the in-process SRT sender/receiver pair (gosrt or srtgo).
type srtTransport interface {
	listen(addr string, s scenario) (benchListener, error)
	dial(addr string, s scenario) (benchConn, error)
}

// recvSnap is a cumulative recovery snapshot from an in-process receiver: how
// many packets the transport's ARQ retransmits and FEC reconstructed, and how
// many it gave up on (net loss the app sees). The fate strip diffs these.
type recvSnap struct{ arq, fec, lost uint64 }

// recvStatsFn reports live receiver recovery, or false if unavailable (a foreign
// subprocess impl, MoQ delivery, or before the receiver has connected).
type recvStatsFn func() (recvSnap, bool)

// contribRelay is the live-tunable impair relay the faders drive — either the
// generic single-flow relay (SRT) or the RIST even/odd relay, behind one face.
// recovery() exposes the receiver's ARQ/FEC/loss counters when the impl is
// in-process (gosrt/srtgo/ristgo); foreign impls report ok=false.
type contribRelay interface {
	setEngine(*iengine.Engine)
	relayStats() (forwarded, dropped uint64)
	recovery() (recvSnap, bool)
	closeRelay()
}

type srtContribRelay struct {
	r    *irelay.Relay
	recv recvStatsFn // nil for foreign/MoQ
}

func (s srtContribRelay) setEngine(e *iengine.Engine) { s.r.SetEngine(e) }
func (s srtContribRelay) relayStats() (uint64, uint64) {
	st := s.r.Stats()
	return st.Forwarded, st.Dropped
}
func (s srtContribRelay) recovery() (recvSnap, bool) {
	if s.recv == nil {
		return recvSnap{}, false
	}
	return s.recv()
}
func (s srtContribRelay) closeRelay() { s.r.Close() }

type ristContribRelay struct {
	r    *iristrelay.Relay
	recv recvStatsFn // nil for foreign
}

func (s ristContribRelay) setEngine(e *iengine.Engine) { s.r.SetEngine(e) }
func (s ristContribRelay) relayStats() (uint64, uint64) {
	st := s.r.Stats()
	return st.Forwarded, st.Dropped
}
func (s ristContribRelay) recovery() (recvSnap, bool) {
	if s.recv == nil {
		return recvSnap{}, false
	}
	return s.recv()
}
func (s ristContribRelay) closeRelay() { s.r.Close() }

// --- per-impl config builders: map the tuned params onto each library's surface ---

// srtScenario builds the SRT live config from the impl's tuned knobs. gosrt
// ignores what it locks (it doesn't pace MaxBW and forces NAK on) — its spec
// simply doesn't offer those keys, so they're absent here and stay at defaults.
func srtScenario(params map[string]string) scenario {
	sc := scenario{
		mode:       "live",
		latency:    pDur(params, "latency", 120),
		payload:    pInt(params, "payload", 1316),
		enc:        pStr(params, "enc", "none"),
		fc:         pInt(params, "fc", 0),
		lossMaxTTL: pInt(params, "lossmaxttl", 0),
		fec:        pBool(params, "fec", false),
	}
	if mbps := pFloat(params, "maxbw", 0); mbps > 0 {
		sc.maxBW = int64(mbps * 1e6 / 8)
	}
	if !pBool(params, "nakreport", true) {
		sc.nakReportOff = true
	}
	return sc
}

func bit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// libsrtURL builds an ffmpeg srt:// endpoint with the tuned knobs as URL params.
func libsrtURL(addr, mode string, params map[string]string) string {
	q := "mode=" + mode + "&transtype=live"
	q += "&latency=" + strconv.Itoa(pInt(params, "latency", 120))
	if mbps := pFloat(params, "maxbw", 0); mbps > 0 {
		q += "&maxbw=" + strconv.FormatInt(int64(mbps*1e6/8), 10)
	} else {
		q += "&maxbw=-1&oheadbw=" + strconv.Itoa(pInt(params, "oheadbw", 25))
	}
	q += "&pkt_size=" + strconv.Itoa(pInt(params, "pkt_size", 1316))
	q += "&ffs=" + strconv.Itoa(pInt(params, "ffs", 25600))
	q += "&mss=" + strconv.Itoa(pInt(params, "mss", 1500))
	q += "&tlpktdrop=" + bit(pBool(params, "tlpktdrop", true))
	q += "&nakreport=" + bit(pBool(params, "nakreport", true))
	if enc := pStr(params, "enc", "none"); enc != "none" {
		q += "&passphrase=" + url.QueryEscape(passphrase) + "&pbkeylen=" + strconv.Itoa(aesKeyLen(enc))
	}
	return "srt://" + addr + "?" + q
}

// srtrustFlags are the CLI flags our tx_sender/tx_receiver examples parse onto
// the srtrust Config builder. Applied identically to caller and listener.
func srtrustFlags(params map[string]string) []string {
	a := []string{
		"--latency", strconv.Itoa(pInt(params, "latency", 120)),
		"--flow-window", strconv.Itoa(pInt(params, "flow_window", 8192)),
		"--mtu", strconv.Itoa(pInt(params, "mtu", 1500)),
	}
	if mbps := pFloat(params, "maxbw", 0); mbps > 0 {
		a = append(a, "--maxbw", strconv.FormatInt(int64(mbps*1e6/8), 10))
	}
	if g := pInt(params, "fec_group", 0); g > 0 {
		a = append(a, "--fec", strconv.Itoa(g))
	}
	if enc := pStr(params, "enc", "none"); enc != "none" {
		a = append(a, "--passphrase", passphrase, "--key-size", strconv.Itoa(aesKeyLen(enc)*8))
	}
	return a
}

func ristProfile(p string) ristgo.Profile {
	switch p {
	case "main":
		return ristgo.ProfileMain
	case "advanced":
		return ristgo.ProfileAdvanced
	default:
		return ristgo.ProfileSimple
	}
}

func ristProfileNum(p string) string {
	switch p {
	case "main":
		return "1"
	case "advanced":
		return "2"
	default:
		return "0"
	}
}

func ccNum(c string) string {
	switch c {
	case "off":
		return "0"
	case "aggressive":
		return "2"
	default:
		return "1"
	}
}

// ristOpts builds ristgo dial/listen options from the tuned knobs. Encryption is
// only applied under Main/Advanced and FEC under Advanced, matching the profile.
func ristOpts(params map[string]string) []ristgo.Option {
	prof := pStr(params, "profile", "simple")
	opts := []ristgo.Option{
		ristgo.WithProfile(ristProfile(prof)),
		ristgo.WithBuffer(pDur(params, "buffer", 200)),
		ristgo.WithRTT(pDur(params, "rtt_min", 5), pDur(params, "rtt_max", 500)),
	}
	if r := pInt(params, "reorder", 0); r > 0 {
		opts = append(opts, ristgo.WithReorderBuffer(time.Duration(r)*time.Millisecond))
	}
	if mbps := pFloat(params, "max_bitrate", 100); mbps > 0 {
		opts = append(opts, ristgo.WithMaxBitrate(int(mbps*1000)))
	}
	if prof != "simple" { // encryption needs Main/Advanced
		if enc := pStr(params, "enc", "none"); enc != "none" {
			bits := 128
			if aesKeyLen(enc) == 32 {
				bits = 256
			}
			opts = append(opts, ristgo.WithSecret(passphrase), ristgo.WithAESKeyBits(bits))
		}
	}
	if prof == "advanced" && pBool(params, "fec", false) {
		opts = append(opts, ristgo.WithFEC(10, 5))
	}
	return opts
}

// ristrustQuery is the rist:// query string for the ristrust example endpoints.
// Encryption is added only under Main/Advanced, compression + recovery-depth only
// under Advanced — matching what each RIST profile actually supports.
func ristrustQuery(params map[string]string) string {
	prof := pStr(params, "profile", "simple")
	v := url.Values{}
	v.Set("buffer", strconv.Itoa(pInt(params, "buffer", 200)))
	v.Set("rtt-min", strconv.Itoa(pInt(params, "rtt_min", 5)))
	v.Set("rtt-max", strconv.Itoa(pInt(params, "rtt_max", 500)))
	v.Set("reorder-buffer", strconv.Itoa(pInt(params, "reorder", 15)))
	v.Set("profile", ristProfileNum(prof))
	v.Set("congestion-control", ccNum(pStr(params, "congestion", "normal")))
	v.Set("max-retries", strconv.Itoa(pInt(params, "max_retries", 20)))
	if prof != "simple" { // encryption needs Main/Advanced
		if enc := pStr(params, "enc", "none"); enc != "none" {
			v.Set("secret", passphrase)
			if aesKeyLen(enc) == 32 {
				v.Set("aes-type", "256")
			} else {
				v.Set("aes-type", "128")
			}
		}
	}
	if prof == "advanced" && pBool(params, "compression", false) { // compression is Advanced-only
		v.Set("compression", "1")
	}
	return v.Encode()
}

// startContribution runs the impl's sender -> impaired relay -> receiver, pushes
// the looped ts, and copies the recovered TS to dst (Prism's stdin), configured
// by the impl's tuned params. It returns the live-tunable relay (faders) and a
// teardown func.
func startContribution(ctx context.Context, impl, ts string, dst io.Writer, params map[string]string) (contribRelay, func(), error) {
	clean, err := iscn.Build(iscn.Scenario{Seed: 0xC0FFEE})
	if err != nil {
		return nil, nil, err
	}
	switch impl {
	case "ristgo":
		return startRistContribution(ctx, clean, ts, dst, params)
	case "librist":
		return startLibristContribution(ctx, clean, ts, dst, params)
	case "ristrust":
		return startRistrustContribution(ctx, clean, ts, dst, params)
	case "libsrt":
		return startLibsrtContribution(ctx, clean, ts, dst, params)
	case "srtrust":
		return startSrtrustContribution(ctx, clean, ts, dst, params)
	case "srtgo":
		return startSrtContribution(ctx, clean, ts, dst, params, srtgoTransport{})
	default: // gosrt
		return startSrtContribution(ctx, clean, ts, dst, params, gosrtTransport{})
	}
}

// startLibsrtContribution drives the reference C++ libsrt (via ffmpeg's
// libsrt-backed srt://) as a subprocess pair: a listener whose recovered TS is
// piped to dst (Prism's stdin), an impaired relay on the contribution, and a
// caller looping the file through it. libsrt's ARQ recovers within the latency.
func startLibsrtContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer, params map[string]string) (contribRelay, func(), error) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, nil, fmt.Errorf("ffmpeg (libsrt) not found")
	}
	lport, err := freeUDPPort()
	if err != nil {
		return nil, nil, err
	}
	lAddr := fmt.Sprintf("127.0.0.1:%d", lport)
	// receiver: SRT listener -> recovered TS on stdout -> dst.
	recv := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error",
		"-i", libsrtURL(lAddr, "listener", params),
		"-c", "copy", "-f", "mpegts", "-")
	rout, err := recv.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := recv.Start(); err != nil {
		return nil, nil, fmt.Errorf("libsrt receiver: %w", err)
	}
	go func() { _, _ = io.Copy(dst, rout) }()
	time.Sleep(800 * time.Millisecond) // let the listener bind

	rl, err := irelay.New(eng, lAddr, nil) // impaired relay -> receiver
	if err != nil {
		killProc(recv)
		return nil, nil, fmt.Errorf("libsrt relay: %w", err)
	}
	// sender: loop the file -> caller -> relay.
	send := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error", "-re",
		"-stream_loop", "-1", "-i", ts, "-c", "copy", "-f", "mpegts",
		libsrtURL(rl.Addr(), "caller", params))
	if err := send.Start(); err != nil {
		rl.Close()
		killProc(recv)
		return nil, nil, fmt.Errorf("libsrt sender: %w", err)
	}
	closer := func() { killProc(send); rl.Close(); killProc(recv) }
	return srtContribRelay{r: rl}, closer, nil
}

// startLibristContribution drives the reference C libRIST (its ristsender/
// ristreceiver CLI, RIST Simple) through the dual-port impair relay. The tools are
// UDP-I/O: we stream the clip to the sender's UDP feed, and drain the receiver's
// UDP output into dst (Prism's stdin). Its ARQ recovers the impaired contribution.
func startLibristContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer, params map[string]string) (contribRelay, func(), error) {
	senderBin, recvBin, dylibDir := libristTools()
	if senderBin == "" || recvBin == "" {
		return nil, nil, fmt.Errorf("libRIST tools (ristsender/ristreceiver) not found; set RISTGO_LIBRIST_TOOLS")
	}
	env := append(os.Environ(), loaderEnv(dylibDir))
	prof := ristProfileNum(pStr(params, "profile", "simple"))
	buf := strconv.Itoa(pInt(params, "buffer", 200))
	// recovery knobs (rtt/reorder) on the receiver input; pacing (cc/bandwidth) on the sender output.
	recvQ := fmt.Sprintf("?rtt-min=%d&rtt-max=%d&reorder-buffer=%d",
		pInt(params, "rtt_min", 5), pInt(params, "rtt_max", 500), pInt(params, "reorder", 15))
	sendQ := fmt.Sprintf("?congestion-control=%s&bandwidth=%d",
		ccNum(pStr(params, "congestion", "normal")), int(pFloat(params, "bandwidth", 100)*1000))
	var encArgs []string // encryption needs Main/Advanced (-p != 0)
	if prof != "0" {
		if enc := pStr(params, "enc", "none"); enc != "none" {
			bits := "128"
			if aesKeyLen(enc) == 32 {
				bits = "256"
			}
			encArgs = []string{"-s", passphrase, "-e", bits}
		}
	}
	rport, err := freeEvenPort()
	if err != nil {
		return nil, nil, err
	}
	feedPort, err := freeUDPPort()
	if err != nil {
		return nil, nil, err
	}
	sinkPort, err := freeUDPPort()
	if err != nil {
		return nil, nil, err
	}
	recvAddr := fmt.Sprintf("127.0.0.1:%d", rport)

	// drain the receiver's recovered UDP output -> dst (Prism stdin).
	sink, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: sinkPort})
	if err != nil {
		return nil, nil, err
	}
	go copyUDPTo(sink, dst)

	recvArgs := append([]string{"-p", prof, "-b", buf}, encArgs...)
	recvArgs = append(recvArgs, "-i", fmt.Sprintf("rist://@%s%s", recvAddr, recvQ), "-o", fmt.Sprintf("udp://127.0.0.1:%d", sinkPort))
	recv := exec.CommandContext(ctx, recvBin, recvArgs...)
	recv.Env = env
	if err := recv.Start(); err != nil {
		sink.Close()
		return nil, nil, fmt.Errorf("librist receiver: %w", err)
	}
	if !waitUDPBound(rport, 5*time.Second) {
		killProc(recv)
		sink.Close()
		return nil, nil, fmt.Errorf("librist receiver never bound %s", recvAddr)
	}

	rl, err := iristrelay.New(eng, recvAddr, nil) // impaired relay -> receiver
	if err != nil {
		killProc(recv)
		sink.Close()
		return nil, nil, fmt.Errorf("librist relay: %w", err)
	}

	sendArgs := append([]string{"-p", prof, "-b", buf}, encArgs...)
	sendArgs = append(sendArgs, "-i", fmt.Sprintf("udp://@127.0.0.1:%d", feedPort), "-o", fmt.Sprintf("rist://%s%s", rl.RTPAddr(), sendQ))
	send := exec.CommandContext(ctx, senderBin, sendArgs...)
	send.Env = env
	if err := send.Start(); err != nil {
		rl.Close()
		killProc(recv)
		sink.Close()
		return nil, nil, fmt.Errorf("librist sender: %w", err)
	}
	if !waitUDPBound(feedPort, 5*time.Second) {
		killProc(send)
		rl.Close()
		killProc(recv)
		sink.Close()
		return nil, nil, fmt.Errorf("librist sender never bound feed %d", feedPort)
	}

	feed, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: feedPort})
	if err != nil {
		killProc(send)
		rl.Close()
		killProc(recv)
		sink.Close()
		return nil, nil, err
	}
	go ristPushLoop(ctx, feed, ts, clipRate(ts))
	closer := func() { killProc(send); killProc(recv); rl.Close(); feed.Close(); sink.Close() }
	return ristContribRelay{r: rl}, closer, nil
}

// startRistrustContribution drives the Rust ristrust (its example sender/receiver,
// RIST Simple) through the dual-port impair relay. Unlike libRIST these are
// stdin/stdout: the sender reads the clip on stdin, the receiver writes the
// recovered TS to stdout -> dst (Prism's stdin). Its ARQ recovers the contribution.
func startRistrustContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer, params map[string]string) (contribRelay, func(), error) {
	senderBin := ristrustExample("sender")
	recvBin := ristrustExample("receiver")
	if senderBin == "" || recvBin == "" {
		return nil, nil, fmt.Errorf("ristrust examples not built; set RISTRUST_DIR or `cargo build --release --example sender --example receiver -p rist`")
	}
	rport, err := freeEvenPort()
	if err != nil {
		return nil, nil, err
	}
	recvAddr := fmt.Sprintf("127.0.0.1:%d", rport)
	q := ristrustQuery(params)

	recv := exec.CommandContext(ctx, recvBin, fmt.Sprintf("rist://%s?%s", recvAddr, q)) // RIST -> stdout
	rout, err := recv.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := recv.Start(); err != nil {
		return nil, nil, fmt.Errorf("ristrust receiver: %w", err)
	}
	go func() { _, _ = io.Copy(dst, rout) }()
	if !waitUDPBound(rport, 5*time.Second) {
		killProc(recv)
		return nil, nil, fmt.Errorf("ristrust receiver never bound %s", recvAddr)
	}

	rl, err := iristrelay.New(eng, recvAddr, nil) // impaired relay -> receiver
	if err != nil {
		killProc(recv)
		return nil, nil, fmt.Errorf("ristrust relay: %w", err)
	}

	send := exec.CommandContext(ctx, senderBin, fmt.Sprintf("rist://%s?%s", rl.RTPAddr(), q)) // stdin -> RIST
	sin, err := send.StdinPipe()
	if err != nil {
		rl.Close()
		killProc(recv)
		return nil, nil, err
	}
	if err := send.Start(); err != nil {
		rl.Close()
		killProc(recv)
		return nil, nil, fmt.Errorf("ristrust sender: %w", err)
	}
	time.Sleep(300 * time.Millisecond) // let the caller establish before feeding
	go ristPushLoop(ctx, sin, ts, clipRate(ts))
	closer := func() { killProc(send); killProc(recv); rl.Close(); sin.Close() }
	return ristContribRelay{r: rl}, closer, nil
}

// startSrtrustContribution drives the Rust srtrust (the tx_sender/tx_receiver
// streaming examples we add to its crate) through the single-flow impair relay,
// stdin/stdout like ristrust: the sender reads the clip on stdin and pushes SRT to
// the relay, the receiver listens and writes the recovered TS to stdout -> dst.
func startSrtrustContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer, params map[string]string) (contribRelay, func(), error) {
	senderBin := srtrustExample("tx_sender")
	recvBin := srtrustExample("tx_receiver")
	if senderBin == "" || recvBin == "" {
		return nil, nil, fmt.Errorf("srtrust examples not built; set SRTRUST_DIR or `cargo build --release --example tx_sender --example tx_receiver -p srt`")
	}
	lport, err := freeUDPPort()
	if err != nil {
		return nil, nil, err
	}
	lAddr := fmt.Sprintf("127.0.0.1:%d", lport)
	flags := srtrustFlags(params)

	recv := exec.CommandContext(ctx, recvBin, append([]string{fmt.Sprint(lport)}, flags...)...) // SRT listener -> stdout
	rout, err := recv.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := recv.Start(); err != nil {
		return nil, nil, fmt.Errorf("srtrust receiver: %w", err)
	}
	go func() { _, _ = io.Copy(dst, rout) }()
	if !waitUDPBound(lport, 5*time.Second) {
		killProc(recv)
		return nil, nil, fmt.Errorf("srtrust receiver never bound %s", lAddr)
	}

	rl, err := irelay.New(eng, lAddr, nil) // impaired relay -> receiver
	if err != nil {
		killProc(recv)
		return nil, nil, fmt.Errorf("srtrust relay: %w", err)
	}

	send := exec.CommandContext(ctx, senderBin, append([]string{rl.Addr()}, flags...)...) // stdin -> SRT caller -> relay
	sin, err := send.StdinPipe()
	if err != nil {
		rl.Close()
		killProc(recv)
		return nil, nil, err
	}
	if err := send.Start(); err != nil {
		rl.Close()
		killProc(recv)
		return nil, nil, fmt.Errorf("srtrust sender: %w", err)
	}
	time.Sleep(300 * time.Millisecond) // let the caller establish before feeding
	go ristPushLoop(ctx, sin, ts, clipRate(ts))
	closer := func() { killProc(send); killProc(recv); rl.Close(); sin.Close() }
	return srtContribRelay{r: rl}, closer, nil
}

// srtrustExample locates a built srtrust example (SRTRUST_DIR or ~/dev/srtrust).
func srtrustExample(name string) string {
	dir := os.Getenv("SRTRUST_DIR")
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "dev", "srtrust")
		}
	}
	p := filepath.Join(dir, "target", "release", "examples", name)
	if !isFile(p) {
		return ""
	}
	return p
}

// copyUDPTo drains a UDP socket's datagrams into w (a recovered-TS sink reader).
func copyUDPTo(conn *net.UDPConn, w io.Writer) {
	buf := make([]byte, 2048)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// startMoQDelivery: the inverse topology — a CLEAN contribution (ts streamed
// straight into dst/Prism) and an IMPAIRED MoQ downlink relay in front of Prism's
// WebTransport port. The browser connects THROUGH the relay (cert-hash returns
// the returned addr), so the faders stress the delivery network; QUIC's reliable
// streams HOL-block under burst with no recovery in the live window. Returns the
// relay, the addr the browser dials, and a teardown.
func startMoQDelivery(ctx context.Context, eng *iengine.Engine, wtPort int, ts string, dst io.Writer, rateBytesPerSec float64) (contribRelay, string, func(), error) {
	if rateBytesPerSec <= 0 {
		rateBytesPerSec = clipRate(ts) // 0 = realtime: the clip's native rate
	}
	go ristPushLoop(ctx, dst, ts, rateBytesPerSec) // clean contribution into Prism
	rl, err := irelay.New(eng, fmt.Sprintf("127.0.0.1:%d", wtPort), nil)
	if err != nil {
		return nil, "", nil, fmt.Errorf("moq downlink relay: %w", err)
	}
	closer := func() { rl.Close() }
	return srtContribRelay{r: rl}, portOnly(rl.Addr()), closer, nil
}

// startSrtContribution: tr's sender -> impaired single-flow relay -> tr's
// receiver -> dst. The SRT impl's ARQ recovers the impaired uplink within budget.
func startSrtContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer, params map[string]string, tr srtTransport) (contribRelay, func(), error) {
	sc := srtScenario(params)
	ln, err := tr.listen("127.0.0.1:0", sc) // receiver
	if err != nil {
		return nil, nil, fmt.Errorf("srt receiver: %w", err)
	}
	rl, err := irelay.New(eng, ln.addr(), nil) // impaired relay -> receiver
	if err != nil {
		ln.Close()
		return nil, nil, fmt.Errorf("srt relay: %w", err)
	}
	var recvMu sync.Mutex
	var recvConn benchConn
	go func() {
		rc, aerr := ln.accept()
		if aerr != nil {
			return
		}
		recvMu.Lock()
		recvConn = rc
		recvMu.Unlock()
		defer rc.Close()
		_, _ = io.Copy(dst, rc)
	}()
	sender, err := tr.dial(rl.Addr(), sc) // sender -> relay
	if err != nil {
		rl.Close()
		ln.Close()
		return nil, nil, fmt.Errorf("srt sender: %w", err)
	}
	go ristPushLoop(ctx, sender, ts, clipRate(ts))
	statsFn := func() (recvSnap, bool) {
		recvMu.Lock()
		rc := recvConn
		recvMu.Unlock()
		if rc == nil {
			return recvSnap{}, false
		}
		rs := rc.stats()     // receiver: FEC reconstructions + net (too-late) loss
		ss := sender.stats() // sender: ARQ retransmits = packets clawed back on NAK
		return recvSnap{arq: ss.retransmits, fec: rs.fecRecovered, lost: rs.recvDropped}, true
	}
	closer := func() { sender.Close(); rl.Close(); ln.Close() }
	return srtContribRelay{r: rl, recv: statsFn}, closer, nil
}

// startRistContribution: ristgo sender -> impaired even/odd relay -> ristgo
// receiver -> dst. RIST's ARQ recovers the impaired contribution.
func startRistContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer, params map[string]string) (contribRelay, func(), error) {
	port, err := freeEvenPort()
	if err != nil {
		return nil, nil, err
	}
	ristAddr := fmt.Sprintf("127.0.0.1:%d", port)
	opts := ristOpts(params)
	recv, err := ristgo.Listen(ctx, ristAddr, opts...) // receiver (io.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("rist receiver: %w", err)
	}
	rl, err := iristrelay.New(eng, ristAddr, nil) // impaired relay -> receiver
	if err != nil {
		recv.Close()
		return nil, nil, fmt.Errorf("rist relay: %w", err)
	}
	go func() { _, _ = io.Copy(dst, recv) }()
	send, err := ristgo.Dial(ctx, rl.RTPAddr(), opts...) // sender -> relay
	if err != nil {
		rl.Close()
		recv.Close()
		return nil, nil, fmt.Errorf("rist sender: %w", err)
	}
	go ristPushLoop(ctx, send, ts, clipRate(ts))
	statsFn := func() (recvSnap, bool) {
		st := recv.Stats()
		return recvSnap{arq: st.Recovered, fec: st.FECRecovered, lost: st.Lost}, true
	}
	closer := func() { send.Close(); rl.Close(); recv.Close() }
	return ristContribRelay{r: rl, recv: statsFn}, closer, nil
}
