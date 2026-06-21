package main

import (
	"io"

	"github.com/zsiec/loom"
)

// Loom bench knobs: the FLOOR proactive code rate (the controller adapts the rate
// up from here to match the measured loss) and the generation size. Loom recovers
// from the code, not from retransmits.
var (
	loomRedundancy    = 0.15
	loomGenSize       = 32
	loomTargetFailure = 1e-3 // per-generation decode-failure target (the QoS knob)
	loomCodingWindow  = 64 // sliding-profile MAX band (the sender adapts the effective span below it to the deadline budget)
)

// loomTransport benches Loom in one of two profiles: the default generation coder
// or, when sliding is set, the band-form sliding-window coder (continuous fungible
// repair, delivery on decode, lower tail latency).
type loomTransport struct{ sliding bool }

func (t loomTransport) name() string {
	if t.sliding {
		return "loom-sld"
	}
	return "loom"
}

func (loomTransport) supports(s scenario) (bool, string) {
	switch {
	case s.mode == "file":
		return false, "live-only"
	case s.enc != "" && s.enc != "none":
		return false, "no encryption yet"
	case s.fec:
		return false, "coding is intrinsic (no SRT packet filter)"
	}
	return true, ""
}

func (t loomTransport) config(s scenario) loom.Config {
	c := loom.DefaultConfig()
	c.SymbolSize = s.payload
	c.GenSize = loomGenSize
	c.Redundancy = loomRedundancy
	c.TargetFailure = loomTargetFailure
	if t.sliding {
		c.Sliding = true
		c.CodingWindow = loomCodingWindow
	}
	if s.latency > 0 {
		c.BufferMicros = s.latency.Microseconds()
	}
	return c
}

type loomConn struct {
	tx *loom.Sender
	rx *loom.Receiver
	sz int
}

func (c loomConn) Write(b []byte) (int, error) {
	if c.tx != nil {
		return c.tx.Write(b)
	}
	return len(b), nil
}

func (c loomConn) Read(b []byte) (int, error) {
	if c.rx != nil {
		return c.rx.Read(b)
	}
	return 0, io.EOF
}

func (c loomConn) Close() error {
	if c.tx != nil {
		return c.tx.Close()
	}
	if c.rx != nil {
		return c.rx.Close()
	}
	return nil
}

func (c loomConn) stats() netStats {
	var ns netStats
	if c.tx != nil {
		st := c.tx.Stats()
		ns.bytesSent = (st.Source + st.Repair) * uint64(c.sz)
		ns.fecExtraSent = st.Repair // repair symbols are Loom's overhead
		ns.retransmits = 0          // Loom never retransmits — recovery is proactive
	}
	if c.rx != nil {
		st := c.rx.Stats()
		ns.bytesRecv = st.Delivered * uint64(c.sz)
		ns.recvLoss = st.Lost
		ns.recvDropped = st.Lost
		ns.fecRecovered = st.Recovered
	}
	return ns
}

type loomListener struct {
	rx *loom.Receiver
	sz int
}

func (l loomListener) accept() (benchConn, error) { return loomConn{rx: l.rx, sz: l.sz}, nil }
func (l loomListener) addr() string               { return l.rx.LocalAddr() }
func (l loomListener) Close() error               { return l.rx.Close() }

func (t loomTransport) listen(addr string, s scenario) (benchListener, error) {
	rx, err := loom.NewReceiver(addr, t.config(s))
	if err != nil {
		return nil, err
	}
	return loomListener{rx: rx, sz: s.payload}, nil
}

func (t loomTransport) dial(addr string, s scenario) (benchConn, error) {
	tx, err := loom.NewSender(addr, t.config(s))
	if err != nil {
		return nil, err
	}
	return loomConn{tx: tx, sz: s.payload}, nil
}
