package main

import (
	"fmt"
	"io"
	"net"
	"time"

	ristgo "github.com/zsiec/ristgo"
)

// ristgo is added to the transport matrix as an ARQ baseline alongside SRT. It is
// connectionless like Loom (NewReceiver binds, NewSender dials). The Advanced
// profile (single UDP port) is used so it works through the relay on any port —
// the Simple profile requires an even RTP / odd RTCP pair, which clashes with the
// relay's arbitrary port. dial settles briefly so the Advanced handshake completes
// before the measured window (the analog of SRT's blocking connect).
type ristgoTransport struct{}

func (ristgoTransport) name() string { return "ristgo" }

func (ristgoTransport) supports(s scenario) (bool, string) {
	switch {
	case s.mode == "file":
		return false, "live-only"
	case s.enc != "" && s.enc != "none":
		return false, "enc not wired in adapter"
	case s.fec:
		return false, "RIST FEC not wired in adapter"
	}
	return true, ""
}

func ristgoConfig(s scenario) ristgo.Config {
	c := ristgo.DefaultConfig() // Advanced profile, cleartext (single port; NACK ARQ)
	if s.latency > 0 {
		c.BufferMin = s.latency
		c.BufferMax = s.latency
	}
	return c
}

type ristgoConn struct {
	tx *ristgo.Sender
	rx *ristgo.Receiver
	sz int
}

func (c ristgoConn) Write(b []byte) (int, error) {
	if c.tx != nil {
		return c.tx.Write(b)
	}
	return len(b), nil
}

func (c ristgoConn) Read(b []byte) (int, error) {
	if c.rx != nil {
		return c.rx.Read(b)
	}
	return 0, io.EOF
}

func (c ristgoConn) Close() error {
	if c.tx != nil {
		return c.tx.Close()
	}
	if c.rx != nil {
		return c.rx.Close()
	}
	return nil
}

func (c ristgoConn) stats() netStats {
	var ns netStats
	if c.tx != nil {
		st := c.tx.Stats()
		ns.bytesSent = st.SentBytes + st.RetransmittedBytes
		ns.retransmits = st.Retransmitted
	}
	if c.rx != nil {
		st := c.rx.Stats()
		ns.bytesRecv = st.ReceivedBytes
		ns.recvLoss = st.Lost
		ns.recvDropped = st.TooLate
		ns.fecRecovered = st.Recovered // ARQ recoveries (not FEC), for the merged view
	}
	return ns
}

type ristgoListener struct {
	rx    *ristgo.Receiver
	bound string
	sz    int
}

func (l ristgoListener) accept() (benchConn, error) { return ristgoConn{rx: l.rx, sz: l.sz}, nil }
func (l ristgoListener) addr() string               { return l.bound }
func (l ristgoListener) Close() error               { return l.rx.Close() }

func (ristgoTransport) listen(addr string, s scenario) (benchListener, error) {
	// ristgo has no LocalAddr(), so resolve an ephemeral port ourselves when asked.
	bound := addr
	if host, port, err := net.SplitHostPort(addr); err == nil && port == "0" {
		p, perr := freeUDPPort() // Advanced is single-port; any free port works
		if perr != nil {
			return nil, perr
		}
		bound = fmt.Sprintf("%s:%d", host, p)
	}
	rx, err := ristgo.NewReceiver(bound, ristgoConfig(s))
	if err != nil {
		return nil, err
	}
	return ristgoListener{rx: rx, bound: bound, sz: s.payload}, nil
}

func (ristgoTransport) dial(addr string, s scenario) (benchConn, error) {
	tx, err := ristgo.NewSender(addr, ristgoConfig(s))
	if err != nil {
		return nil, err
	}
	// Let the Advanced handshake complete before the measured window so early
	// writes are not dropped pre-auth (mirrors SRT's blocking connect). Scale with
	// the path RTT.
	time.Sleep(4*s.im.delay + 300*time.Millisecond)
	return ristgoConn{tx: tx, sz: s.payload}, nil
}
