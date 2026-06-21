package main

import (
	"fmt"
	"strings"
	"time"

	gosrt "github.com/datarhei/gosrt"
	srtgo "github.com/zsiec/srtgo"
)

const passphrase = "perf-harness-secret-passphrase" // 30 bytes, within SRT's 10..80

// netStats is the normalized, library-agnostic stat snapshot.
type netStats struct {
	bytesSent, bytesRecv uint64
	retransmits          uint64
	recvLoss             uint64 // packets the receiver detected lost
	recvDropped          uint64 // too-late drops (TLPKTDROP)
	fecRecovered         uint64 // packets reconstructed by FEC (srtgo only)
	fecExtraSent         uint64 // FEC repair packets sent (srtgo only)
	rttMS                float64
}

type benchConn interface {
	Write([]byte) (int, error)
	Read([]byte) (int, error)
	Close() error
	stats() netStats
}

type benchListener interface {
	accept() (benchConn, error)
	addr() string
	Close() error
}

type transport interface {
	name() string
	supports(s scenario) (bool, string)
	listen(bindAddr string, s scenario) (benchListener, error)
	dial(remoteAddr string, s scenario) (benchConn, error)
}

func encParams(enc string) (pass string, keyLen, cryptoMode int, ok bool) {
	switch enc {
	case "", "none":
		return "", 0, 0, true
	case "ctr-128":
		return passphrase, 16, srtgo.CryptoModeCTR, true
	case "ctr-192":
		return passphrase, 24, srtgo.CryptoModeCTR, true
	case "ctr-256":
		return passphrase, 32, srtgo.CryptoModeCTR, true
	case "gcm-128":
		return passphrase, 16, srtgo.CryptoModeGCM, true
	case "gcm-256":
		return passphrase, 32, srtgo.CryptoModeGCM, true
	}
	return "", 0, 0, false
}

// ---------- gosrt ----------

type gosrtTransport struct{}

func (gosrtTransport) name() string { return "gosrt" }

func (gosrtTransport) supports(s scenario) (bool, string) {
	if s.mode == "file" {
		return false, "live-only (no file/FileCC mode)"
	}
	if s.fec {
		return false, "no FEC / packet filter"
	}
	if strings.HasPrefix(s.enc, "gcm") {
		return false, "no AES-GCM (CTR only)"
	}
	return true, ""
}

func gosrtConfig(s scenario) gosrt.Config {
	c := gosrt.DefaultConfig()
	if s.latency > 0 {
		c.Latency = s.latency
	}
	c.PayloadSize = uint32(s.payload)
	c.PeerIdleTimeout = 60 * time.Second
	c.AllowPeerIpChange = true // relay keeps source stable, but be safe
	if s.maxBW > 0 {
		c.MaxBW = s.maxBW // note: gosrt does not actually pace on this
	}
	if s.fc > 0 {
		c.FC = uint32(s.fc)
	}
	if s.lossMaxTTL > 0 {
		c.LossMaxTTL = uint32(s.lossMaxTTL)
	}
	pass, keyLen, _, _ := encParams(s.enc)
	if pass != "" {
		c.Passphrase = pass
		c.PBKeylen = keyLen
	}
	return c
}

type gosrtConn struct{ c gosrt.Conn }

func (g gosrtConn) Write(b []byte) (int, error) { return g.c.Write(b) }
func (g gosrtConn) Read(b []byte) (int, error)  { return g.c.Read(b) }
func (g gosrtConn) Close() error                { return g.c.Close() }
func (g gosrtConn) stats() netStats {
	var s gosrt.Statistics
	g.c.Stats(&s)
	return netStats{
		bytesSent:   s.Accumulated.ByteSent,
		bytesRecv:   s.Accumulated.ByteRecv,
		retransmits: s.Accumulated.PktRetrans,
		recvLoss:    s.Accumulated.PktRecvLoss,
		recvDropped: s.Accumulated.PktRecvDrop,
		rttMS:       s.Instantaneous.MsRTT,
	}
}

type gosrtListener struct {
	ln   gosrt.Listener
	pass string
}

func (l gosrtListener) accept() (benchConn, error) {
	req, err := l.ln.Accept2()
	if err != nil {
		return nil, err
	}
	// An encrypted incoming connection requires the listener to supply the
	// passphrase before Accept (conn_request.go:395 rejects otherwise).
	if req.IsEncrypted() && l.pass != "" {
		if err := req.SetPassphrase(l.pass); err != nil {
			req.Reject(0)
			return nil, fmt.Errorf("set passphrase: %w", err)
		}
	}
	c, err := req.Accept()
	if err != nil {
		return nil, err
	}
	return gosrtConn{c}, nil
}
func (l gosrtListener) addr() string { return l.ln.Addr().String() }
func (l gosrtListener) Close() error { l.ln.Close(); return nil }

func (gosrtTransport) listen(addr string, s scenario) (benchListener, error) {
	ln, err := gosrt.Listen("srt", addr, gosrtConfig(s))
	if err != nil {
		return nil, err
	}
	pass, _, _, _ := encParams(s.enc)
	return gosrtListener{ln: ln, pass: pass}, nil
}

func (gosrtTransport) dial(addr string, s scenario) (benchConn, error) {
	c, err := gosrt.Dial("srt", addr, gosrtConfig(s))
	if err != nil {
		return nil, err
	}
	return gosrtConn{c}, nil
}

// ---------- srtgo ----------

type srtgoTransport struct{}

func (srtgoTransport) name() string { return "srtgo" }

func (srtgoTransport) supports(s scenario) (bool, string) {
	if _, _, _, ok := encParams(s.enc); !ok {
		return false, "unknown encryption"
	}
	return true, ""
}

func srtgoConfig(s scenario) srtgo.Config {
	c := srtgo.DefaultConfig()
	if s.latency > 0 {
		c.Latency = s.latency
	}
	c.PayloadSize = s.payload
	c.PeerIdleTimeout = 60 * time.Second
	// Uncap the 1 Gbps live default unless the scenario asks for a cap.
	if s.maxBW > 0 {
		c.MaxBW = s.maxBW
	} else {
		c.MaxBW = 10_000_000_000 / 8 // 10 Gbps
	}
	if s.mode == "file" {
		c.TransType = srtgo.TransTypeFile
	}
	if s.fc > 0 {
		c.FC = s.fc
	}
	if s.lossMaxTTL > 0 {
		c.LossMaxTTL = s.lossMaxTTL
	}
	if s.nakReportOff {
		off := false
		c.NAKReport = &off
	}
	if s.fec {
		c.PacketFilter = "fec,cols:10,rows:5,layout:staircase,arq:onreq"
	}
	pass, keyLen, cryptoMode, _ := encParams(s.enc)
	if pass != "" {
		c.Passphrase = pass
		c.KeyLength = keyLen
		c.CryptoMode = cryptoMode
	}
	return c
}

type srtgoConn struct{ c *srtgo.Conn }

func (g srtgoConn) Write(b []byte) (int, error) { return g.c.Write(b) }
func (g srtgoConn) Read(b []byte) (int, error)  { return g.c.Read(b) }
func (g srtgoConn) Close() error                { return g.c.Close() }
func (g srtgoConn) stats() netStats {
	s := g.c.Stats(false)
	return netStats{
		bytesSent:    s.SentBytes,
		bytesRecv:    s.RecvBytes,
		retransmits:  s.Retransmits,
		recvLoss:     s.RecvLoss,
		recvDropped:  s.RecvDropped,
		fecRecovered: s.RcvFilterSupply,
		fecExtraSent: s.SndFilterExtra,
		rttMS:        float64(s.RTT) / float64(time.Millisecond),
	}
}

type srtgoListener struct{ ln *srtgo.Listener }

func (l srtgoListener) accept() (benchConn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, err
	}
	return srtgoConn{c}, nil
}
func (l srtgoListener) addr() string { return l.ln.Addr().String() }
func (l srtgoListener) Close() error { return l.ln.Close() }

func (srtgoTransport) listen(addr string, s scenario) (benchListener, error) {
	ln, err := srtgo.Listen(addr, srtgoConfig(s))
	if err != nil {
		return nil, err
	}
	return srtgoListener{ln}, nil
}

func (srtgoTransport) dial(addr string, s scenario) (benchConn, error) {
	c, err := srtgo.Dial(addr, srtgoConfig(s))
	if err != nil {
		return nil, err
	}
	return srtgoConn{c}, nil
}
