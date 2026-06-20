package main

import (
	"math/rand"
	"net"
	"sync"
	"time"
)

// impairment describes a symmetric network condition applied to every forwarded
// datagram in both directions.
type impairment struct {
	lossPct float64       // independent per-packet drop probability [0,1]
	delay   time.Duration // base one-way delay added on each hop
	jitter  time.Duration // uniform extra delay in [0, jitter)
}

func (im impairment) none() bool {
	return im.lossPct == 0 && im.delay == 0 && im.jitter == 0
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

	// counters
	fwd     uint64
	dropped uint64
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
	if r.im.lossPct > 0 {
		r.rngMu.Lock()
		drop := r.rng.Float64() < r.im.lossPct
		r.rngMu.Unlock()
		if drop {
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
