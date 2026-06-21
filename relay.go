package main

import (
	"math/rand"
	"net"
	"sync"
	"time"
)

// impairment describes a symmetric network condition applied to every forwarded
// datagram in both directions.
//
// Loss is one of two models. The default is i.i.d. Bernoulli at lossPct
// (independent per packet). When the Gilbert-Elliott parameters are set (geR > 0)
// the relay instead drives a 2-state GOOD/BAD channel: loss is drawn at the
// current state's probability, then the state transitions by geP (good→bad) and
// geR (bad→good). This produces bursty, correlated loss — the same mean loss but
// concentrated in runs, which an i.i.d.-sized FEC controller silently
// under-protects. Both models draw from the relay's single seeded RNG, so a run is
// reproducible by seed regardless of model.
type impairment struct {
	lossPct float64       // independent per-packet drop probability [0,1]
	delay   time.Duration // base one-way delay added on each hop
	jitter  time.Duration // uniform extra delay in [0, jitter)

	// Gilbert-Elliott bursty loss (active when geR > 0). Mean burst length is
	// 1/geR packets; steady-state bad fraction is geP/(geP+geR).
	geGoodLoss float64 // per-packet loss probability in the GOOD state (usually ~0)
	geBadLoss  float64 // per-packet loss probability in the BAD state (usually high)
	geP        float64 // GOOD→BAD transition probability per forwarded packet
	geR        float64 // BAD→GOOD transition probability per forwarded packet
}

func (im impairment) none() bool {
	return im.lossPct == 0 && !im.geActive() && im.delay == 0 && im.jitter == 0
}

// geActive reports whether the Gilbert-Elliott model should drive loss instead of
// the i.i.d. lossPct. A non-zero bad→good rate is the activation switch.
func (im impairment) geActive() bool {
	return im.geR > 0
}

// relay is an in-process symmetric UDP proxy. The receiver listens on its own
// address; the relay binds a single socket and the sender dials the relay. The
// relay learns the sender address from the first inbound datagram and forwards
// sender<->receiver, applying identical impairment on each hop. Using one socket
// keeps source addresses stable, so neither SRT stack sees a peer-IP change.
type relay struct {
	pc       *net.UDPConn
	upstream *net.UDPAddr // the receiver's listen address
	im       impairment
	rng      *rand.Rand
	rngMu    sync.Mutex

	mu     sync.Mutex
	sender *net.UDPAddr // learned from first packet not coming from upstream

	closed chan struct{}
	wg     sync.WaitGroup

	// Gilbert-Elliott channel state, guarded by rngMu (the same lock that serializes
	// the RNG, since the state transition and the loss draw must move together).
	geBad bool // true when the channel is in the BAD state

	// counters
	fwd     uint64
	dropped uint64

	// Realized loss stats, used by the GE sweep to self-document the loss the relay
	// actually produced. seen counts loss decisions taken; lost counts drops; bursts
	// counts maximal runs of consecutive drops (so meanBurst = lost/bursts).
	statSeen   uint64
	statLost   uint64
	statBursts uint64
	statInRun  bool // whether the previous loss decision was a drop
}

// newRelay binds the relay socket on 127.0.0.1 and forwards to upstreamAddr.
func newRelay(upstreamAddr string, im impairment, seed int64) (*relay, error) {
	up, err := net.ResolveUDPAddr("udp", upstreamAddr)
	if err != nil {
		return nil, err
	}
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, err
	}
	r := &relay{
		pc:       pc,
		upstream: up,
		im:       im,
		rng:      rand.New(rand.NewSource(seed)),
		closed:   make(chan struct{}),
	}
	r.wg.Add(1)
	go r.loop()
	return r, nil
}

func (r *relay) addr() string { return r.pc.LocalAddr().String() }

func (r *relay) loop() {
	defer r.wg.Done()
	buf := make([]byte, 2048)
	for {
		select {
		case <-r.closed:
			return
		default:
		}
		_ = r.pc.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, src, err := r.pc.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		// Decide destination: a packet from upstream goes to the sender; anything
		// else is from the sender and goes upstream (and identifies the sender).
		var dst *net.UDPAddr
		if udpEqual(src, r.upstream) {
			r.mu.Lock()
			dst = r.sender
			r.mu.Unlock()
			if dst == nil {
				continue // no sender learned yet
			}
		} else {
			r.mu.Lock()
			if r.sender == nil {
				r.sender = src
			}
			r.mu.Unlock()
			dst = r.upstream
		}

		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		r.forward(pkt, dst)
	}
}

func (r *relay) forward(pkt []byte, dst *net.UDPAddr) {
	if r.im.geActive() || r.im.lossPct > 0 {
		if r.lossDrop() {
			r.dropped++
			return
		}
	}
	delay := r.im.delay
	if r.im.jitter > 0 {
		r.rngMu.Lock()
		delay += time.Duration(r.rng.Int63n(int64(r.im.jitter)))
		r.rngMu.Unlock()
	}
	r.fwd++
	if delay <= 0 {
		_, _ = r.pc.WriteToUDP(pkt, dst)
		return
	}
	r.wg.Add(1)
	time.AfterFunc(delay, func() {
		defer r.wg.Done()
		select {
		case <-r.closed:
			return
		default:
			_, _ = r.pc.WriteToUDP(pkt, dst)
		}
	})
}

// lossDrop returns whether this forwarded packet is dropped, advancing the loss
// model and recording realized stats. Under Gilbert-Elliott it draws at the
// current state's probability, then transitions GOOD↔BAD; otherwise it draws the
// i.i.d. lossPct. All randomness comes from the single seeded RNG under rngMu, so
// the drop sequence is reproducible by seed.
func (r *relay) lossDrop() bool {
	r.rngMu.Lock()
	var drop bool
	if r.im.geActive() {
		p := r.im.geGoodLoss
		if r.geBad {
			p = r.im.geBadLoss
		}
		drop = r.rng.Float64() < p
		// Transition by the current state's escape probability. Draw the transition
		// AFTER the loss draw so the per-packet RNG consumption order is fixed.
		if r.geBad {
			if r.rng.Float64() < r.im.geR {
				r.geBad = false
			}
		} else {
			if r.rng.Float64() < r.im.geP {
				r.geBad = true
			}
		}
	} else {
		drop = r.rng.Float64() < r.im.lossPct
	}
	// Realized-loss accounting: count each decision, each drop, and each maximal run
	// of consecutive drops (a new burst starts on a drop that follows a non-drop).
	r.statSeen++
	if drop {
		r.statLost++
		if !r.statInRun {
			r.statBursts++
		}
	}
	r.statInRun = drop
	r.rngMu.Unlock()
	return drop
}

// lossStats returns the realized marginal loss fraction and mean burst length
// (consecutive dropped packets) the relay produced, so a sweep can report what the
// channel actually delivered rather than the configured target.
func (r *relay) lossStats() (lossFrac, meanBurst float64) {
	r.rngMu.Lock()
	defer r.rngMu.Unlock()
	if r.statSeen > 0 {
		lossFrac = float64(r.statLost) / float64(r.statSeen)
	}
	if r.statBursts > 0 {
		meanBurst = float64(r.statLost) / float64(r.statBursts)
	}
	return lossFrac, meanBurst
}

func (r *relay) close() {
	close(r.closed)
	_ = r.pc.SetReadDeadline(time.Now())
	// give scheduled delayed packets a brief chance to fire, then stop the socket
	time.Sleep(50 * time.Millisecond)
	_ = r.pc.Close()
	r.wg.Wait()
}

func udpEqual(a, b *net.UDPAddr) bool {
	return a != nil && b != nil && a.Port == b.Port && a.IP.Equal(b.IP)
}
