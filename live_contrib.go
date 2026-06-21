package main

import (
	"context"
	"fmt"
	"io"
	"os/exec"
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
	{"ristgo", "ristgo", "rist"},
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
	case "libsrt":
		return startLibsrtContribution(ctx, clean, ts, dst)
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
