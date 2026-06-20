package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	iengine "github.com/zsiec/impair/engine"
	ifec "github.com/zsiec/impair/fec"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iscn "github.com/zsiec/impair/scenario"
	ristgo "github.com/zsiec/ristgo"
)

// runFEC is the P2.5 SMPTE ST 2022-1 FEC vertical: drive a real ristgo sender/
// receiver with 1-D column-only FEC through an FEC-ISOLATING relay that drops a
// known set of media packets (a deterministic droplist), forwards the column-FEC
// stream clean, and SWALLOWS RTCP so ARQ cannot recover — leaving FEC as the only
// recovery path. The bond oracle's FEC twin then cross-checks the realized
// droplist against what the matrix can recover, and verifies ristgo's
// self-reported FECRecovered never exceeds that ceiling.
func runFEC(outDir string, reps int) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	const L, D = 10, 5
	m := ifec.Matrix{L: L, D: D} // 1-D column-only
	const total = 200            // four L*D=50 blocks

	// Each scenario drops media by ingress sequence (1-based) within block 1
	// (media indices 50..99), so media index = ingress Seq - 1 and the
	// within-block position is index%50.
	scns := []struct {
		name     string
		dropSeqs []uint64
	}{
		{"fec-single", []uint64{71}},                          // 1 loss, alone in its column -> recoverable
		{"fec-burst-distinct-cols", []uint64{61, 62, 63, 64}}, // burst of 4 in distinct columns -> all recoverable
		{"fec-samecol-residual", []uint64{61, 71}},            // 2 losses in one column -> 1-D cannot recover
	}

	var results []ires.Result
	emit := func(r ires.Result) {
		results = append(results, r)
		fmt.Printf("%-9s %-24s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	for _, s := range scns {
		emit(runFECCell(s.name, m, s.dropSeqs, total))
	}

	mx := ires.NewMatrix("Impair/Transit-WPT — RIST 2022-1 FEC", time.Now().UTC().Format(time.RFC3339), results)
	htmlPath := filepath.Join(outDir, "matrix.html")
	jsonPath := filepath.Join(outDir, "matrix.json")
	if err := writeFile(htmlPath, func(f *os.File) error { return ireport.WriteHTML(f, mx) }); err != nil {
		return err
	}
	if err := writeFile(jsonPath, func(f *os.File) error { return ireport.WriteJSON(f, mx) }); err != nil {
		return err
	}
	fmt.Printf("\nmatrix: %s  (and %s)\n", htmlPath, jsonPath)
	return nil
}

func runFECCell(name string, m ifec.Matrix, dropSeqs []uint64, total int) ires.Result {
	res := ires.Result{Lib: "ristgo", Scenario: name}
	block := m.Block()

	// Droplist engine: drop exactly the listed media ingress seqs (no delay — FEC
	// isolation means loss only).
	sc := iscn.Scenario{Name: name, Seed: 1,
		Pipeline: []iscn.Stage{{DropList: &iscn.DropListParams{Seqs: dropSeqs}}}}
	eng, err := iscn.Build(sc)
	if err != nil {
		res.Err = "build: " + err.Error()
		return res
	}

	recvBase, err := freeFECBase()
	if err != nil {
		res.Err = "port: " + err.Error()
		return res
	}
	recvAddr := fmt.Sprintf("127.0.0.1:%d", recvBase)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := []ristgo.Option{ristgo.WithProfile(ristgo.ProfileSimple), ristgo.WithBuffer(200 * time.Millisecond),
		ristgo.WithFEC(m.L, m.D), ristgo.WithColumnOnlyFEC()}

	recv, err := ristgo.Listen(ctx, recvAddr, opts...)
	if err != nil {
		res.Err = "listen: " + err.Error()
		return res
	}
	defer recv.Close()

	rl, qm, err := newFECRelay(eng, recvBase)
	if err != nil {
		res.Err = "relay: " + err.Error()
		return res
	}
	defer rl.Close()

	// Receiver goroutine: count distinct delivered seqs (FEC-recovered packets are
	// delivered too).
	rxCh := make(chan int, 1)
	go func() {
		seen := map[uint32]bool{}
		buf := make([]byte, transitPayload*2)
		for {
			n, rerr := recv.Read(buf)
			if n >= 8 {
				seq := binary.BigEndian.Uint32(buf[0:4])
				if binary.BigEndian.Uint32(buf[4:8]) == seq^contentMask {
					seen[seq] = true
				}
			}
			if rerr != nil {
				break
			}
		}
		rxCh <- len(seen)
	}()

	send, err := ristgo.Dial(ctx, fmt.Sprintf("127.0.0.1:%d", qm), opts...)
	if err != nil {
		res.Err = "dial: " + err.Error()
		return res
	}

	const rate = 5e6 / 8.0
	start := time.Now()
	var sentBytes float64
	sent := 0
	msg := make([]byte, transitPayload)
	for i := 0; i < total; i++ {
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

	time.Sleep(2 * time.Second) // drain: let FEC reconstruct end-of-block losses
	stats := recv.Stats()
	_ = send.Close()
	_ = recv.Close()
	var delivered int
	select {
	case delivered = <-rxCh:
	case <-time.After(3 * time.Second):
	}
	rl.Close()

	// Map the realized droplist (media ingress Seq, 1-based) to within-block
	// positions for the FEC model (all drops sit in one block by construction).
	lost := make([]int, 0, len(dropSeqs))
	for _, s := range rl.droppedSeqs() {
		lost = append(lost, int((s-1)%uint64(block)))
	}

	in := ifec.Input{
		Lib: "ristgo", Scenario: name, Matrix: m, Total: sent,
		Lost: lost, Delivered: delivered, ClaimedFEC: int(stats.FECRecovered), ARQIsolated: true,
		Metrics: map[string]float64{
			"sent":         float64(sent),
			"delivered":    float64(delivered),
			"relayDropped": float64(rl.dropCount()),
			"fecRecovered": float64(stats.FECRecovered),
			"arqRecovered": float64(stats.Recovered),
			"statsLost":    float64(stats.Lost),
		},
	}
	return ifec.ResultFor(in)
}

// --- FEC-isolating relay (media impaired, column-FEC clean, RTCP swallowed) ---

type fecRelay struct {
	mediaC, rtcpC, colC *net.UDPConn
	recvMedia, recvCol  *net.UDPAddr
	eng                 *iengine.Engine
	base                time.Time

	mu      sync.Mutex
	dropped []uint64 // ingress media Seq (1-based) the engine dropped
	fwd     uint64

	closed chan struct{}
	once   sync.Once
	wg     sync.WaitGroup
}

// newFECRelay binds the relay's media/RTCP/col-FEC ports (Qm, Qm+1, Qm+2) and
// forwards to the receiver at recvBase (media), recvBase+2 (column FEC). It
// returns the even media port Qm the sender must dial.
func newFECRelay(eng *iengine.Engine, recvBase int) (*fecRelay, int, error) {
	media, rtcp, col, qm, err := bindFECPorts()
	if err != nil {
		return nil, 0, err
	}
	lo := net.IPv4(127, 0, 0, 1)
	r := &fecRelay{
		mediaC: media, rtcpC: rtcp, colC: col,
		recvMedia: &net.UDPAddr{IP: lo, Port: recvBase},
		recvCol:   &net.UDPAddr{IP: lo, Port: recvBase + 2},
		eng:       eng, base: time.Now(), closed: make(chan struct{}),
	}
	r.wg.Add(3)
	go r.mediaLoop()
	go r.forwardLoop(r.colC, r.recvCol) // column FEC: clean passthrough
	go r.swallowLoop(r.rtcpC)           // RTCP: discard so ARQ cannot recover
	return r, qm, nil
}

func (r *fecRelay) droppedSeqs() []uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uint64(nil), r.dropped...)
}

func (r *fecRelay) dropCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.dropped)
}

func (r *fecRelay) mediaLoop() {
	defer r.wg.Done()
	buf := make([]byte, 2048)
	for {
		select {
		case <-r.closed:
			return
		default:
		}
		_ = r.mediaC.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, _, err := r.mediaC.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		recvAt := time.Since(r.base).Nanoseconds()
		data := make([]byte, n)
		copy(data, buf[:n])
		for _, a := range r.eng.Handle(iengine.Packet{Data: data, Dir: iengine.C2S}, recvAt) {
			if a.Kind == iengine.Drop {
				r.mu.Lock()
				r.dropped = append(r.dropped, a.Seq)
				r.mu.Unlock()
				continue
			}
			_, _ = r.mediaC.WriteToUDP(a.Data, r.recvMedia)
			r.mu.Lock()
			r.fwd++
			r.mu.Unlock()
		}
	}
}

func (r *fecRelay) forwardLoop(conn *net.UDPConn, dst *net.UDPAddr) {
	defer r.wg.Done()
	buf := make([]byte, 2048)
	for {
		select {
		case <-r.closed:
			return
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		_, _ = conn.WriteToUDP(buf[:n], dst)
	}
}

func (r *fecRelay) swallowLoop(conn *net.UDPConn) {
	defer r.wg.Done()
	buf := make([]byte, 2048)
	for {
		select {
		case <-r.closed:
			return
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if _, _, err := conn.ReadFromUDP(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
	}
}

func (r *fecRelay) Close() {
	r.once.Do(func() {
		close(r.closed)
		for _, c := range []*net.UDPConn{r.mediaC, r.rtcpC, r.colC} {
			_ = c.SetReadDeadline(time.Now())
			_ = c.Close()
		}
		r.wg.Wait()
	})
}

// bindFECPorts binds an even media port Qm and the adjacent Qm+1 (RTCP) and Qm+2
// (column FEC) on 127.0.0.1.
func bindFECPorts() (media, rtcp, col *net.UDPConn, base int, err error) {
	lo := net.IPv4(127, 0, 0, 1)
	for tries := 0; tries < 64; tries++ {
		m, e := net.ListenUDP("udp", &net.UDPAddr{IP: lo, Port: 0})
		if e != nil {
			continue
		}
		p := m.LocalAddr().(*net.UDPAddr).Port
		if p%2 != 0 {
			m.Close()
			continue
		}
		rc, e1 := net.ListenUDP("udp", &net.UDPAddr{IP: lo, Port: p + 1})
		if e1 != nil {
			m.Close()
			continue
		}
		cc, e2 := net.ListenUDP("udp", &net.UDPAddr{IP: lo, Port: p + 2})
		if e2 != nil {
			m.Close()
			rc.Close()
			continue
		}
		return m, rc, cc, p, nil
	}
	return nil, nil, nil, 0, fmt.Errorf("fecRelay: no free media/+1/+2 UDP port triple")
}

// freeFECBase finds an even port whose +1 and +2 successors are also free (the
// receiver binds media P, RTCP P+1, column FEC P+2).
func freeFECBase() (int, error) {
	lo := net.IPv4(127, 0, 0, 1)
	for tries := 0; tries < 64; tries++ {
		c0, err := net.ListenUDP("udp", &net.UDPAddr{IP: lo, Port: 0})
		if err != nil {
			continue
		}
		p := c0.LocalAddr().(*net.UDPAddr).Port
		c0.Close()
		if p%2 != 0 {
			continue
		}
		c1, e1 := net.ListenUDP("udp", &net.UDPAddr{IP: lo, Port: p + 1})
		if e1 != nil {
			continue
		}
		c2, e2 := net.ListenUDP("udp", &net.UDPAddr{IP: lo, Port: p + 2})
		if e2 != nil {
			c1.Close()
			continue
		}
		c1.Close()
		c2.Close()
		return p, nil
	}
	return 0, fmt.Errorf("no free FEC receiver port base")
}
