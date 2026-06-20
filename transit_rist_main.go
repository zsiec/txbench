package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	irelay "github.com/zsiec/impair/relay"
	ireport "github.com/zsiec/impair/report"
	ires "github.com/zsiec/impair/result"
	iscn "github.com/zsiec/impair/scenario"
	"github.com/zsiec/ristgo"
)

// runRistMain runs the two encrypted RIST profiles — MAIN (GRE + DTLS) and
// ADVANCED (GRE + native PSK-AES-256 + payload compression) — through the generic
// single-port impair relay (Main/Advanced tunnel each path over ONE UDP port,
// unlike Simple's even/odd RTP/RTCP pair, so the profile-agnostic relay carries
// them; the RIST-Simple even/odd relay can't). Both media planes are OPAQUE
// (DTLS / PSK-AES), so per the encrypted-payload posture (Option a) we impair
// payload-AGNOSTICALLY (loss/delay) and grade delivery + secure-session survival
// — never selective drop. The Advanced rows additionally exercise Advanced-only
// features (Compression fails config validation on Simple/Main). ristgo<->ristgo
// is the capability proof; cross-impl encrypted rows (libRIST<->ristgo) are a
// follow-on, since ristrust's DTLS is codec-only.
func runRistMain(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	clean := iscn.Scenario{Name: "clean", Seed: 1, Encrypted: true}
	lossy := iscn.Scenario{Name: "lossy", Seed: 1, Encrypted: true,
		Pipeline: []iscn.Stage{{Loss: &iscn.LossParams{P: 0.01}}, {Delay: &iscn.DelayParams{BaseMs: 20}}}}
	scns := []struct {
		name string
		sc   iscn.Scenario
		cfg  func() ristgo.Config
		enc  string
	}{
		// Main profile: GRE + DTLS.
		{"main-dtls-clean", clean, ristMainCfg, "DTLS"},
		{"main-dtls-lossy", lossy, ristMainCfg, "DTLS"},
		// Advanced profile: PSK-AES-256 + payload compression (Advanced-only
		// features that fail config validation on Simple/Main — genuinely Advanced).
		{"adv-psk-clean", clean, ristAdvCfg, "PSK-AES-256+compress"},
		{"adv-psk-lossy", lossy, ristAdvCfg, "PSK-AES-256+compress"},
	}
	var results []ires.Result
	for _, s := range scns {
		r := runRistMainCell(s.name, s.sc, s.cfg, s.enc)
		results = append(results, r)
		fmt.Printf("%-9s %-18s -> %-11s %s\n", r.Lib, r.Scenario, r.Verdict(), checkSummary(r))
	}
	m := ires.NewMatrix("Impair/Transit-WPT — RIST Main + Advanced (encrypted profiles)", time.Now().UTC().Format(time.RFC3339), results)
	htmlPath := filepath.Join(outDir, "matrix.html")
	jsonPath := filepath.Join(outDir, "matrix.json")
	if err := writeFile(htmlPath, func(f *os.File) error { return ireport.WriteHTML(f, m) }); err != nil {
		return err
	}
	if err := writeFile(jsonPath, func(f *os.File) error { return ireport.WriteJSON(f, m) }); err != nil {
		return err
	}
	fmt.Printf("\nmatrix: %s  (and %s)\n", htmlPath, jsonPath)
	return nil
}

func ristMainCfg() ristgo.Config {
	c := ristgo.DefaultConfig()
	c.Profile = ristgo.ProfileMain
	c.BufferMin = 200 * time.Millisecond
	c.BufferMax = 200 * time.Millisecond
	c.DTLS = &ristgo.DTLSConfig{PSK: []byte("transit-wpt-main-dtls-psk-key-0"), PSKIdentity: "transit-wpt"}
	return c
}

// ristAdvCfg is the RIST Advanced profile with native GRE PSK-AES-256 encryption
// and payload compression — both Advanced-profile features (Compression fails
// config validation on Simple/Main, so this exercises genuinely-Advanced paths,
// not just a re-skinned Main).
func ristAdvCfg() ristgo.Config {
	c := ristgo.DefaultConfig()
	c.Profile = ristgo.ProfileAdvanced
	c.BufferMin = 200 * time.Millisecond
	c.BufferMax = 200 * time.Millisecond
	c.Secret = "transit-wpt-adv-psk-secret-0"
	c.AESKeyBits = 256
	c.Compression = true
	return c
}

const ristMainChunk = 1200

// runRistMainCell runs one Main+DTLS transfer through an impair relay applying sc
// and grades delivery + handshake survival from the receiver and the relay ledger.
func runRistMainCell(name string, sc iscn.Scenario, cfgFn func() ristgo.Config, enc string) ires.Result {
	res := ires.Result{Lib: "ristgo", Scenario: name}
	eng, err := iscn.Build(sc)
	if err != nil {
		res.Err = "build: " + err.Error()
		return res
	}
	port, err := freeUDPPort()
	if err != nil {
		res.Err = "port: " + err.Error()
		return res
	}
	recvAddr := fmt.Sprintf("127.0.0.1:%d", port)

	rx, err := ristgo.NewReceiver(recvAddr, cfgFn())
	if err != nil {
		res.Err = "receiver: " + err.Error()
		return res
	}
	defer rx.Close()

	rl, err := irelay.New(eng, recvAddr, nil)
	if err != nil {
		res.Err = "relay: " + err.Error()
		return res
	}
	defer rl.Close()

	tx, err := ristgo.NewSender(rl.Addr(), cfgFn())
	if err != nil {
		res.Err = "sender: " + err.Error()
		return res
	}
	defer tx.Close()

	// Receiver: count delivered media bytes until the stream ends.
	var recvBytes int64
	rxDone := make(chan struct{})
	go func() {
		defer close(rxDone)
		buf := make([]byte, 8192)
		_ = rx.SetReadDeadline(time.Now().Add(12 * time.Second))
		for {
			n, rerr := rx.Read(buf)
			if n > 0 {
				atomic.AddInt64(&recvBytes, int64(n))
				_ = rx.SetReadDeadline(time.Now().Add(2 * time.Second))
			}
			if rerr != nil {
				return
			}
		}
	}()

	// Sender: ~5 Mbps for ~600 chunks (~0.7 MB), spanning enough wall-clock for
	// the DTLS handshake + a few hundred ms of ARQ recovery under loss.
	const rate = 5e6 / 8.0
	const total = 600
	msg := make([]byte, ristMainChunk)
	start := time.Now()
	var sentBytes float64
	sent := 0
	_ = tx.SetWriteDeadline(time.Now().Add(12 * time.Second))
	for i := 0; i < total; i++ {
		if d := time.Until(start.Add(time.Duration(sentBytes / rate * float64(time.Second)))); d > 0 {
			time.Sleep(d)
		}
		if _, werr := tx.Write(msg); werr != nil {
			break
		}
		sent++
		sentBytes += ristMainChunk
	}
	time.Sleep(1500 * time.Millisecond) // let ARQ + the merge buffer settle
	_ = tx.Close()
	_ = rx.Close()
	<-rxDone

	sentTotal := int64(sent) * ristMainChunk
	got := atomic.LoadInt64(&recvBytes)
	deliveredPct := 100.0
	if sentTotal > 0 {
		deliveredPct = 100 * float64(got) / float64(sentTotal)
	}
	if deliveredPct > 100 {
		deliveredPct = 100
	}
	drops := rl.Stats().Dropped

	res.Metrics = map[string]float64{
		"sentBytes":    float64(sentTotal),
		"recvBytes":    float64(got),
		"deliveredPct": round2(deliveredPct),
		"relayDropped": float64(drops),
	}
	res.Checks = []ires.Check{
		ristMainHandshake(got, enc),
		ristMainEncrypted(enc),
		ristMainDelivery(name, deliveredPct, drops),
	}
	return res
}

// ristMainHandshake: did the encrypted RIST session establish through the
// impaired link? Any delivered media means the handshake/key-exchange completed.
func ristMainHandshake(recvBytes int64, enc string) ires.Check {
	c := ires.Check{Name: "secure-session"}
	if recvBytes > 0 {
		c.Verdict = ires.Pass
		c.Detail = enc + "-secured session established through the relay; media flowed"
	} else {
		c.Verdict = ires.Fail
		c.Detail = "no media delivered — " + enc + " handshake/key-exchange did not survive the link"
	}
	return c
}

// ristMainEncrypted records the encrypted-posture stance: the media plane is
// opaque, so it is impaired payload-agnostically, never selectively.
func ristMainEncrypted(enc string) ires.Check {
	return ires.Check{Name: "encrypted-posture", Verdict: ires.Pass,
		Detail: enc + " media plane is opaque — impaired payload-agnostically (loss/delay), graded on delivery + session survival; a selective-drop cell would be refused (RequiresCleartext)"}
}

// ristMainDelivery grades how much of the encrypted media survived — RIST ARQ
// recovers moderate loss; clean should be ~complete.
func ristMainDelivery(name string, deliveredPct float64, drops uint64) ires.Check {
	c := ires.Check{Name: "delivery"}
	switch {
	case strings.HasSuffix(name, "-clean"):
		if deliveredPct >= 99 {
			c.Verdict = ires.Pass
		} else {
			c.Verdict = ires.Warn
		}
		c.Detail = fmt.Sprintf("clean baseline: %.1f%% of encrypted media delivered", deliveredPct)
	case deliveredPct >= 95:
		c.Verdict = ires.Pass
		c.Detail = fmt.Sprintf("RIST ARQ held: %.1f%% delivered under %d relay drops", deliveredPct, drops)
	case deliveredPct >= 60:
		c.Verdict = ires.Warn
		c.Detail = fmt.Sprintf("degraded: %.1f%% delivered under %d relay drops", deliveredPct, drops)
	default:
		c.Verdict = ires.Fail
		c.Detail = fmt.Sprintf("collapsed: only %.1f%% delivered under %d relay drops", deliveredPct, drops)
	}
	return c
}
