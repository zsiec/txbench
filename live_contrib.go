package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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

// contribRelay is the live-tunable impair relay the faders drive — either the
// generic single-flow relay (SRT) or the RIST even/odd relay, behind one face.
type contribRelay interface {
	setEngine(*iengine.Engine)
	relayStats() (forwarded, dropped uint64)
	closeRelay()
}

type srtContribRelay struct{ r *irelay.Relay }

func (s srtContribRelay) setEngine(e *iengine.Engine) { s.r.SetEngine(e) }
func (s srtContribRelay) relayStats() (uint64, uint64) {
	st := s.r.Stats()
	return st.Forwarded, st.Dropped
}
func (s srtContribRelay) closeRelay() { s.r.Close() }

type ristContribRelay struct{ r *iristrelay.Relay }

func (s ristContribRelay) setEngine(e *iengine.Engine) { s.r.SetEngine(e) }
func (s ristContribRelay) relayStats() (uint64, uint64) {
	st := s.r.Stats()
	return st.Forwarded, st.Dropped
}
func (s ristContribRelay) closeRelay() { s.r.Close() }

// startContribution runs the impl's sender -> impaired relay -> receiver, pushes
// the looped ts, and copies the recovered TS to dst (Prism's stdin). It returns
// the live-tunable relay (for the faders) and a teardown func.
func startContribution(ctx context.Context, impl, ts string, dst io.Writer) (contribRelay, func(), error) {
	clean, err := iscn.Build(iscn.Scenario{Seed: 0xC0FFEE})
	if err != nil {
		return nil, nil, err
	}
	switch impl {
	case "ristgo":
		return startRistContribution(ctx, clean, ts, dst)
	case "librist":
		return startLibristContribution(ctx, clean, ts, dst)
	case "ristrust":
		return startRistrustContribution(ctx, clean, ts, dst)
	case "libsrt":
		return startLibsrtContribution(ctx, clean, ts, dst)
	case "srtrust":
		return startSrtrustContribution(ctx, clean, ts, dst)
	case "srtgo":
		return startSrtContribution(ctx, clean, ts, dst, srtgoTransport{})
	default: // gosrt
		return startSrtContribution(ctx, clean, ts, dst, gosrtTransport{})
	}
}

// startLibsrtContribution drives the reference C++ libsrt (via ffmpeg's
// libsrt-backed srt://) as a subprocess pair: a listener whose recovered TS is
// piped to dst (Prism's stdin), an impaired relay on the contribution, and a
// caller looping the file through it. libsrt's ARQ recovers within the latency.
func startLibsrtContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer) (contribRelay, func(), error) {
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
		"-i", fmt.Sprintf("srt://%s?mode=listener&latency=120&transtype=live", lAddr),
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
		fmt.Sprintf("srt://%s?mode=caller&latency=120&transtype=live", rl.Addr()))
	if err := send.Start(); err != nil {
		rl.Close()
		killProc(recv)
		return nil, nil, fmt.Errorf("libsrt sender: %w", err)
	}
	closer := func() { killProc(send); rl.Close(); killProc(recv) }
	return srtContribRelay{rl}, closer, nil
}

// startLibristContribution drives the reference C libRIST (its ristsender/
// ristreceiver CLI, RIST Simple) through the dual-port impair relay. The tools are
// UDP-I/O: we stream the clip to the sender's UDP feed, and drain the receiver's
// UDP output into dst (Prism's stdin). Its ARQ recovers the impaired contribution.
func startLibristContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer) (contribRelay, func(), error) {
	senderBin, recvBin, dylibDir := libristTools()
	if senderBin == "" || recvBin == "" {
		return nil, nil, fmt.Errorf("libRIST tools (ristsender/ristreceiver) not found; set RISTGO_LIBRIST_TOOLS")
	}
	env := append(os.Environ(), loaderEnv(dylibDir))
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

	recv := exec.CommandContext(ctx, recvBin, "-p", "0", "-b", "200",
		"-i", fmt.Sprintf("rist://@%s", recvAddr), "-o", fmt.Sprintf("udp://127.0.0.1:%d", sinkPort))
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

	send := exec.CommandContext(ctx, senderBin, "-p", "0", "-b", "200",
		"-i", fmt.Sprintf("udp://@127.0.0.1:%d", feedPort), "-o", fmt.Sprintf("rist://%s", rl.RTPAddr()))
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
	go ristPushLoop(ctx, feed, ts, moqRateBytesPerSec)
	closer := func() { killProc(send); killProc(recv); rl.Close(); feed.Close(); sink.Close() }
	return ristContribRelay{rl}, closer, nil
}

// startRistrustContribution drives the Rust ristrust (its example sender/receiver,
// RIST Simple) through the dual-port impair relay. Unlike libRIST these are
// stdin/stdout: the sender reads the clip on stdin, the receiver writes the
// recovered TS to stdout -> dst (Prism's stdin). Its ARQ recovers the contribution.
func startRistrustContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer) (contribRelay, func(), error) {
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

	recv := exec.CommandContext(ctx, recvBin, fmt.Sprintf("rist://%s?buffer=200", recvAddr)) // RIST -> stdout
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

	send := exec.CommandContext(ctx, senderBin, fmt.Sprintf("rist://%s?buffer=200", rl.RTPAddr())) // stdin -> RIST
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
	go ristPushLoop(ctx, sin, ts, moqRateBytesPerSec)
	closer := func() { killProc(send); killProc(recv); rl.Close(); sin.Close() }
	return ristContribRelay{rl}, closer, nil
}

// startSrtrustContribution drives the Rust srtrust (the tx_sender/tx_receiver
// streaming examples we add to its crate) through the single-flow impair relay,
// stdin/stdout like ristrust: the sender reads the clip on stdin and pushes SRT to
// the relay, the receiver listens and writes the recovered TS to stdout -> dst.
func startSrtrustContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer) (contribRelay, func(), error) {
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

	recv := exec.CommandContext(ctx, recvBin, fmt.Sprint(lport)) // SRT listener -> stdout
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

	send := exec.CommandContext(ctx, senderBin, rl.Addr()) // stdin -> SRT caller -> relay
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
	go ristPushLoop(ctx, sin, ts, moqRateBytesPerSec)
	closer := func() { killProc(send); killProc(recv); rl.Close(); sin.Close() }
	return srtContribRelay{rl}, closer, nil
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
func startMoQDelivery(ctx context.Context, eng *iengine.Engine, wtPort int, ts string, dst io.Writer) (contribRelay, string, func(), error) {
	go ristPushLoop(ctx, dst, ts, moqRateBytesPerSec) // clean contribution into Prism
	rl, err := irelay.New(eng, fmt.Sprintf("127.0.0.1:%d", wtPort), nil)
	if err != nil {
		return nil, "", nil, fmt.Errorf("moq downlink relay: %w", err)
	}
	closer := func() { rl.Close() }
	return srtContribRelay{rl}, portOnly(rl.Addr()), closer, nil
}

// startSrtContribution: tr's sender -> impaired single-flow relay -> tr's
// receiver -> dst. The SRT impl's ARQ recovers the impaired uplink within budget.
func startSrtContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer, tr srtTransport) (contribRelay, func(), error) {
	sc := scenario{mode: "live", latency: 120 * time.Millisecond, payload: 1316, enc: "none"}
	ln, err := tr.listen("127.0.0.1:0", sc) // receiver
	if err != nil {
		return nil, nil, fmt.Errorf("srt receiver: %w", err)
	}
	rl, err := irelay.New(eng, ln.addr(), nil) // impaired relay -> receiver
	if err != nil {
		ln.Close()
		return nil, nil, fmt.Errorf("srt relay: %w", err)
	}
	go func() {
		recv, aerr := ln.accept()
		if aerr != nil {
			return
		}
		defer recv.Close()
		_, _ = io.Copy(dst, recv)
	}()
	sender, err := tr.dial(rl.Addr(), sc) // sender -> relay
	if err != nil {
		rl.Close()
		ln.Close()
		return nil, nil, fmt.Errorf("srt sender: %w", err)
	}
	go ristPushLoop(ctx, sender, ts, moqRateBytesPerSec)
	closer := func() { sender.Close(); rl.Close(); ln.Close() }
	return srtContribRelay{rl}, closer, nil
}

// startRistContribution: ristgo sender -> impaired even/odd relay -> ristgo
// receiver -> dst. RIST's ARQ recovers the impaired contribution.
func startRistContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer) (contribRelay, func(), error) {
	port, err := freeEvenPort()
	if err != nil {
		return nil, nil, err
	}
	ristAddr := fmt.Sprintf("127.0.0.1:%d", port)
	opts := []ristgo.Option{ristgo.WithProfile(ristgo.ProfileSimple), ristgo.WithBuffer(200 * time.Millisecond)}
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
	go ristPushLoop(ctx, send, ts, moqRateBytesPerSec)
	closer := func() { send.Close(); rl.Close(); recv.Close() }
	return ristContribRelay{rl}, closer, nil
}
