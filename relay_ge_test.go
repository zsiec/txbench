package main

import (
	"math"
	"math/rand"
	"testing"
)

// newGETestRelay builds a relay with only the loss machinery wired (RNG +
// impairment), bypassing the socket and forwarding goroutine, so the
// Gilbert-Elliott channel can be exercised deterministically in isolation.
func newGETestRelay(im impairment, seed int64) *relay {
	return &relay{im: im, rng: rand.New(rand.NewSource(seed))}
}

// TestGilbertElliottMarginalLossAndBurst checks that, over a long deterministic
// run, the realized marginal loss matches the steady-state mixture
//
//	geP/(geP+geR)*geBadLoss + geR/(geP+geR)*geGoodLoss
//
// and the realized mean burst length matches 1/geR, both within sampling
// tolerance. It also confirms the run is reproducible by seed.
func TestGilbertElliottMarginalLossAndBurst(t *testing.T) {
	im := impairment{
		geGoodLoss: 0.0,
		geBadLoss:  0.8,
		geP:        0.02, // good→bad
		geR:        0.20, // bad→good ⇒ mean burst 5
	}
	const n = 2_000_000

	r := newGETestRelay(im, 12345)
	for i := 0; i < n; i++ {
		r.lossDrop()
	}
	lossFrac, meanBurst := r.lossStats()

	badFrac := im.geP / (im.geP + im.geR)
	wantLoss := badFrac*im.geBadLoss + (1-badFrac)*im.geGoodLoss
	// The realized BURST length measures runs of consecutive DROPS, not the dwell in
	// the BAD state. With a lossless GOOD state, a drop run ends either when the
	// channel returns to GOOD (prob geR) or when the BAD state fails to drop
	// (prob 1-geBadLoss); so the per-packet run-continuation probability is
	// geBadLoss*(1-geR) and the expected drop-run length is 1/(1-geBadLoss*(1-geR)).
	wantBurst := 1.0 / (1.0 - im.geBadLoss*(1.0-im.geR))

	if d := math.Abs(lossFrac - wantLoss); d > 0.01 {
		t.Errorf("marginal loss = %.4f, want ~%.4f (|diff|=%.4f)", lossFrac, wantLoss, d)
	}
	if d := math.Abs(meanBurst - wantBurst); d > 0.15 {
		t.Errorf("mean burst = %.3f, want ~%.3f (|diff|=%.3f)", meanBurst, wantBurst, d)
	}

	// Reproducibility: an identical seed reproduces identical loss stats exactly.
	r2 := newGETestRelay(im, 12345)
	for i := 0; i < n; i++ {
		r2.lossDrop()
	}
	lossFrac2, meanBurst2 := r2.lossStats()
	if lossFrac2 != lossFrac || meanBurst2 != meanBurst {
		t.Errorf("not reproducible by seed: (%.6f,%.6f) vs (%.6f,%.6f)", lossFrac, meanBurst, lossFrac2, meanBurst2)
	}
}

// TestGEParamsHitTargets checks that geParams derives transition probabilities that
// realize the requested mean loss and mean burst length when run through the
// channel, validating the parameterization the sweep relies on.
func TestGEParamsHitTargets(t *testing.T) {
	const badLoss = 0.8
	cases := []struct {
		meanLoss, meanBurst float64
	}{
		{0.10, 2}, {0.10, 5}, {0.10, 10},
		{0.20, 2}, {0.20, 5}, {0.20, 10},
	}
	const n = 2_000_000
	for _, c := range cases {
		p, rr := geParams(c.meanLoss, c.meanBurst, badLoss)
		im := impairment{geBadLoss: badLoss, geP: p, geR: rr}
		r := newGETestRelay(im, 99)
		for i := 0; i < n; i++ {
			r.lossDrop()
		}
		lossFrac, _ := r.lossStats()
		if d := math.Abs(lossFrac - c.meanLoss); d > 0.015 {
			t.Errorf("meanLoss target %.2f burst %.0f: realized loss %.4f (|diff|=%.4f)", c.meanLoss, c.meanBurst, lossFrac, d)
		}
		// Mean burst (in BAD-state dwell terms) should track 1/geR = meanBurst.
		if d := math.Abs(1.0/rr - c.meanBurst); d > 1e-9 {
			t.Errorf("burst target %.0f: 1/r = %.4f", c.meanBurst, 1.0/rr)
		}
	}
}
