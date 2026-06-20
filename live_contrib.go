package main

import (
	"context"
	"fmt"
	"io"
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

// contribProtos are the selectable LIVE transports. SRT/RIST stress the
// CONTRIBUTION first mile (ARQ defends it); MoQ stresses the DELIVERY downlink
// (no recovery in the live window). Each isolates one transport on its leg.
var contribProtos = []struct{ key, label, impl, leg string }{
	{"srt", "SRT", "gosrt", "contribution"},
	{"rist", "RIST", "ristgo", "contribution"},
	{"moq", "MoQ", "prism", "delivery"},
}

func contribLabel(key string) string {
	for _, p := range contribProtos {
		if p.key == key {
			return p.label
		}
	}
	return "SRT"
}

// contribLeg returns the impaired leg ("contribution"|"delivery") for proto.
func contribLeg(key string) string {
	for _, p := range contribProtos {
		if p.key == key {
			return p.leg
		}
	}
	return "contribution"
}

func validContribProto(key string) bool {
	for _, p := range contribProtos {
		if p.key == key {
			return true
		}
	}
	return false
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

// startContribution runs sender -> impaired relay -> receiver for proto, pushes
// the looped ts, and copies the recovered TS to dst (Prism's stdin). It returns
// the live-tunable relay (for the faders) and a teardown func.
func startContribution(ctx context.Context, proto, ts string, dst io.Writer) (contribRelay, func(), error) {
	clean, err := iscn.Build(iscn.Scenario{Seed: 0xC0FFEE})
	if err != nil {
		return nil, nil, err
	}
	if proto == "rist" {
		return startRistContribution(ctx, clean, ts, dst)
	}
	return startSrtContribution(ctx, clean, ts, dst)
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

// startSrtContribution: gosrt sender -> impaired single-flow relay -> gosrt
// receiver -> dst. gosrt's ARQ recovers the impaired uplink within its latency.
func startSrtContribution(ctx context.Context, eng *iengine.Engine, ts string, dst io.Writer) (contribRelay, func(), error) {
	sc := scenario{mode: "live", latency: 120 * time.Millisecond, payload: 1316, enc: "none"}
	ln, err := gosrtTransport{}.listen("127.0.0.1:0", sc) // receiver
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
	sender, err := gosrtTransport{}.dial(rl.Addr(), sc) // sender -> relay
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
