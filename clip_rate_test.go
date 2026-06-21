package main

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type countWriter struct{ n int64 }

func (c *countWriter) Write(b []byte) (int, error) {
	atomic.AddInt64(&c.n, int64(len(b)))
	return len(b), nil
}

// TestClipRatePacing verifies (1) the clip's native rate is measured from its PTS
// span (~5.3 Mbps, NOT the nominal 8 Mbps fallback), and (2) ristPushLoop at that
// rate actually paces — i.e. the contribution legs deliver at realtime, not the
// full-line-rate blast that over-delivered frames.
func TestClipRatePacing(t *testing.T) {
	ts := filepath.Join(prismRoot(), "test", "harness", "BigBuckBunny_256x144-24fps.ts")
	if !isFile(ts) {
		t.Skip("clip not found: " + ts)
	}

	rate := measureClipRate(ts)
	mbps := rate * 8 / 1e6
	t.Logf("measured clip rate = %.2f Mbps", mbps)
	if mbps < 3 || mbps > 7 {
		t.Fatalf("measured rate %.2f Mbps is implausible (PTS span parse failed -> would fall back / over-deliver)", mbps)
	}

	// Drive ristPushLoop at the measured rate and confirm the effective output
	// tracks it (within tolerance), proving the leg paces instead of blasting.
	cw := &countWriter{}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	start := time.Now()
	ristPushLoop(ctx, cw, ts, rate)
	el := time.Since(start).Seconds()
	got := float64(atomic.LoadInt64(&cw.n)) * 8 / 1e6 / el
	t.Logf("paced output = %.2f Mbps over %.1fs (target %.2f Mbps)", got, el, mbps)
	if got > mbps*1.3 {
		t.Fatalf("not paced: %.2f Mbps >> target %.2f Mbps", got, mbps)
	}
}
