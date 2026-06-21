package main

import (
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// liveParam is one tunable knob a LIVE implementation exposes. The console
// renders these as controls; the chosen value flows back as ?p_<key>=<v> and the
// impl's runner maps it onto that library's real config surface. Changing any
// value re-arms the session (transport config is connection-time), so the toxic
// faders stay hot while the per-impl knobs reboot the leg.
type liveParam struct {
	Key   string   `json:"key"`
	Label string   `json:"label"`
	Kind  string   `json:"kind"` // range | select | toggle
	Unit  string   `json:"unit,omitempty"`
	Def   string   `json:"def"`
	Min   float64  `json:"min,omitempty"`
	Max   float64  `json:"max,omitempty"`
	Step  float64  `json:"step,omitempty"`
	Opts  []string `json:"opts,omitempty"` // select values (label == value)
	Prof  []string `json:"prof,omitempty"` // RIST: profiles this knob is valid under (empty = all)
	Help  string   `json:"help"`
}

func rng(key, label string, min, max, step float64, def, unit, help string) liveParam {
	return liveParam{Key: key, Label: label, Kind: "range", Min: min, Max: max, Step: step, Def: def, Unit: unit, Help: help}
}
func sel(key, label string, opts []string, def, help string) liveParam {
	return liveParam{Key: key, Label: label, Kind: "select", Opts: opts, Def: def, Help: help}
}
func tog(key, label, def, help string) liveParam {
	return liveParam{Key: key, Label: label, Kind: "toggle", Def: def, Help: help}
}

// gated marks a knob as valid only under the listed RIST profiles — the console
// reveals it when one of those profiles is selected, and the runner only applies
// it then. (Simple has no encryption; Advanced unlocks FEC/compression.)
func gated(p liveParam, prof ...string) liveParam { p.Prof = prof; return p }

var encRIST = []string{"none", "aes-128", "aes-256"}

var (
	encSRTctr   = []string{"none", "ctr-128", "ctr-192", "ctr-256"}
	encSRTfull  = []string{"none", "ctr-128", "ctr-192", "ctr-256", "gcm-128", "gcm-256"}
	encAES      = []string{"none", "aes-128", "aes-192", "aes-256"}
	profileRIST = []string{"simple", "main", "advanced"}
	ccRIST      = []string{"off", "normal", "aggressive"}
)

// liveParamSpecs is the per-implementation knob surface. Each list is curated to
// the high-leverage parameters that visibly change recovery under impairment and
// are actually wireable through the bench's invocation of that impl. The surfaces
// differ on purpose — gosrt force-locks NAK/too-late-drop and doesn't pace on
// MaxBW, whereas srtgo paces, toggles NAK, and does GCM/FEC; MoQ delivery is
// impairment-dominant, so Prism exposes only the contribution bitrate.
var liveParamSpecs = map[string][]liveParam{
	// SRT — gosrt (pure Go; Validate() locks NAK/TLPKTDROP on, doesn't pace MaxBW).
	"gosrt": {
		rng("latency", "Latency", 20, 2000, 10, "120", "ms", "TSBPD receive buffer — the retransmit window. Higher rides out deeper loss at the cost of glass-to-glass delay. The primary recovery knob."),
		rng("payload", "Payload", 188, 1456, 4, "1316", "B", "Bytes per SRT packet. Smaller = finer loss granularity and faster per-packet rexmit, more header overhead."),
		rng("fc", "Flow window", 2000, 100000, 1000, "25600", "pkt", "In-flight unACKed packet cap. Too small throttles throughput on high-latency links."),
		rng("lossmaxttl", "Reorder tol.", 0, 40, 1, "0", "pkt", "Defers a NAK N packets so out-of-order arrivals aren't reported lost. Raise under reorder/jitter to cut needless retransmits."),
		sel("enc", "Encryption", encSRTctr, "none", "AES-CTR (gosrt is CTR-only). CPU cost only — does not change loss recovery."),
	},
	// SRT — srtgo (pure Go; real live pacer, GCM, FEC, toggleable NAK).
	"srtgo": {
		rng("latency", "Latency", 20, 2000, 10, "120", "ms", "TSBPD receive buffer — the retransmit window. Higher rides out deeper loss at the cost of delay."),
		rng("payload", "Payload", 188, 1456, 4, "1316", "B", "Bytes per SRT packet. Smaller = finer loss granularity, more overhead."),
		rng("fc", "Flow window", 2000, 100000, 1000, "25600", "pkt", "In-flight unACKed packet cap."),
		rng("maxbw", "Max bitrate", 0, 100, 1, "0", "Mbps", "Send-rate cap — srtgo ACTUALLY paces on this (gosrt doesn't). 0 = uncapped. Set near offered load to watch pacing/queueing under jitter."),
		rng("lossmaxttl", "Reorder tol.", 0, 40, 1, "0", "pkt", "Defers a NAK to absorb reorder; raise under reorder/jitter."),
		tog("nakreport", "NAK report", "on", "Periodic re-request of still-missing packets. Off relies on immediate NAK only — slower recovery of repeated loss. (gosrt locks this on; srtgo lets you turn it off.)"),
		tog("fec", "FEC", "off", "Packet-filter FEC reconstructs loss with no rexmit round-trip, at a bandwidth cost. srtgo-only."),
		sel("enc", "Encryption", encSRTfull, "none", "AES — CTR or authenticated GCM (srtgo supports GCM; gosrt doesn't)."),
	},
	// SRT — libsrt (reference C++ via ffmpeg's srt:// URL — the richest SRT surface).
	"libsrt": {
		rng("latency", "Latency", 20, 2000, 10, "120", "ms", "Receiver buffer / retransmit window (sets rcv+peer latency; effective = max of the two ends)."),
		rng("maxbw", "Max bitrate", 0, 100, 1, "0", "Mbps", "Total send-rate cap incl. retransmits. 0 = auto (derived from overhead headroom)."),
		rng("oheadbw", "Overhead", 5, 100, 5, "25", "%", "Headroom above stream rate reserved for retransmits — only when Max bitrate = 0/auto. Raise to recover more under heavy loss."),
		rng("pkt_size", "Payload", 188, 1456, 4, "1316", "B", "MPEG-TS payload per SRT packet. 1316 = 7×188 fits one UDP frame."),
		rng("ffs", "Flow window", 2000, 100000, 1000, "25600", "pkt", "Congestion-window ceiling (max unACKed in flight)."),
		rng("mss", "MSS", 576, 1500, 4, "1500", "B", "Path MTU for SRT/UDP. Lower (e.g. 1400) avoids fragmentation on tunnels/VPNs."),
		tog("tlpktdrop", "Too-late drop", "on", "Drop packets that miss the latency deadline (keeps A/V realtime under loss). Off favors completeness over timeliness."),
		tog("nakreport", "NAK report", "on", "Receiver periodically re-requests still-missing packets — improves recovery on bursty links."),
		sel("enc", "Encryption", encAES, "none", "AES; pbkeylen 16/24/32. Must match on both ends or the handshake fails."),
	},
	// SRT — srtrust (Rust; flags wired into our tx_sender/tx_receiver examples).
	"srtrust": {
		rng("latency", "Latency", 20, 2000, 10, "120", "ms", "TSBPD latency window (negotiated = max of the two ends)."),
		rng("flow_window", "Flow window", 2000, 100000, 1000, "8192", "pkt", "In-flight unACKed packet cap (~flow_window/latency pkt/s)."),
		rng("maxbw", "Max bitrate", 0, 100, 1, "0", "Mbps", "Sender pacing cap (LiveCC). 0 = unpaced (sends as fast as submitted)."),
		rng("mtu", "MTU", 576, 1500, 4, "1500", "B", "Max UDP packet; payload ≈ MTU − headers. Lower avoids path fragmentation."),
		rng("fec_group", "FEC group", 0, 20, 1, "0", "pkt", "Row-FEC: one parity per N packets recovers a single loss with no rexmit RTT. 0 = off. (Incompatible with GCM.)"),
		sel("enc", "Encryption", encAES, "none", "AES-CTR 128/192/256."),
	},
	// RIST — ristgo (Go; even/odd relay). Profile gates which knobs appear:
	// Simple = ARQ only, Main unlocks encryption, Advanced unlocks FEC.
	"ristgo": {
		sel("profile", "Profile", profileRIST, "simple", "Simple = ARQ only; Main unlocks encryption; Advanced unlocks FEC. Must match both ends — the impair relay drives RIST Simple even/odd ports, so impairment behaves most faithfully on Simple."),
		rng("buffer", "Buffer", 50, 2000, 10, "200", "ms", "Fixed recovery window — time for NACK retransmits to land before playout. The primary RIST recovery knob."),
		rng("rtt_min", "RTT min", 1, 200, 1, "5", "ms", "Floor on the RTT estimate that times NACK retries. Raise on jittery/high-RTT links to stop premature retransmit requests."),
		rng("rtt_max", "RTT max", 50, 1000, 10, "500", "ms", "Ceiling on the RTT estimate — caps how long a packet is chased before re-NACK."),
		rng("reorder", "Reorder buf", 0, 200, 5, "15", "ms", "Hold for out-of-order packets before declaring a gap lost (≤ buffer). Higher tolerates more reordering without spurious NACKs."),
		rng("max_bitrate", "Max bitrate", 1, 100, 1, "100", "Mbps", "Caps total send rate incl. retransmits; too low starves recovery under burst loss."),
		gated(sel("enc", "Encryption", encRIST, "none", "AES pre-shared-key encryption. RIST Simple has no encryption — select Main or Advanced to unlock it."), "main", "advanced"),
		gated(tog("fec", "FEC", "off", "ST 2022-1 FEC (10×5) recovers loss with no NACK round-trip — complements ARQ on high-RTT links — at a bandwidth cost. Advanced profile."), "advanced"),
	},
	// RIST — librist (reference C; ristsender/ristreceiver, CLI flags + rist:// URL).
	"librist": {
		sel("profile", "Profile", profileRIST, "simple", "0=Simple, 1=Main (unlocks encryption), 2=Advanced. Must match both ends; the impair relay drives RIST Simple even/odd ports."),
		rng("buffer", "Buffer", 50, 2000, 10, "200", "ms", "Recovery buffer (retransmit window), the -b flag. Larger survives higher loss/RTT at the cost of latency."),
		rng("rtt_min", "RTT min", 1, 200, 1, "5", "ms", "Floors the retransmit-request interval; too low spams NAKs on high-RTT links."),
		rng("rtt_max", "RTT max", 50, 1000, 10, "500", "ms", "Caps retransmit backoff — raise for long-fat/satellite paths."),
		rng("reorder", "Reorder buf", 0, 200, 5, "15", "ms", "Wait window before a gap is declared a loss — absorbs network reordering."),
		sel("congestion", "Congestion", ccRIST, "normal", "off/normal/aggressive retransmit pacing against the bandwidth cap."),
		rng("bandwidth", "Max bitrate", 1, 100, 1, "100", "Mbps", "Caps retransmission bitrate; too low starves recovery under burst loss."),
		gated(sel("enc", "Encryption", encRIST, "none", "AES PSK (-s / -e). RIST Simple has no encryption — select Main or Advanced to unlock it."), "main", "advanced"),
	},
	// RIST — ristrust (Rust; example sender/receiver, rist:// URL params).
	"ristrust": {
		sel("profile", "Profile", profileRIST, "simple", "0=Simple, 1=Main (unlocks encryption), 2=Advanced (unlocks compression + recovery depth). The impair relay drives RIST Simple even/odd ports."),
		rng("buffer", "Buffer", 50, 2000, 10, "200", "ms", "Recovery buffer (sets min+max). Longer ARQ window survives more loss/jitter at the cost of latency."),
		rng("rtt_min", "RTT min", 1, 200, 1, "5", "ms", "RTT-estimate floor used to time retransmits; too low = premature/excess NACKs."),
		rng("rtt_max", "RTT max", 50, 1000, 10, "500", "ms", "RTT-estimate ceiling — caps how long recovery waits before re-NACK."),
		rng("reorder", "Reorder buf", 0, 200, 5, "15", "ms", "Out-of-order window before a gap is NACKed (≤ buffer)."),
		sel("congestion", "Congestion", ccRIST, "normal", "Retransmit pacing mode against the bandwidth cap."),
		rng("max_retries", "Max retries", 1, 100, 1, "20", "×", "NACK attempts per missing packet before giving up; higher recovers more under sustained loss."),
		gated(sel("enc", "Encryption", encRIST, "none", "AES PSK (?secret + ?aes-type). RIST Simple has no encryption — select Main or Advanced to unlock it."), "main", "advanced"),
		gated(tog("compression", "Compression", "off", "LZ4 payload compression on the send path. Advanced profile only."), "advanced"),
	},
	// MoQ — Prism (delivery is impairment-dominant; the faders are the knobs).
	"prism": {
		rng("contrib_rate", "Contribution", 0, 20, 1, "0", "Mbps", "Ingest pacing into Prism. 0 = realtime (the clip's native ~5.3 Mbps). Raise to force a higher bitrate — bigger MoQ objects HOL-block more bytes per QUIC-downlink loss, so the picture collapses harder. MoQ delivery has no transport ARQ; the impairment faders are its real knobs."),
	},
}

func paramsFor(impl string) []liveParam { return liveParamSpecs[impl] }

// defaultParams is the impl's knobs at their spec defaults.
func defaultParams(impl string) map[string]string {
	m := map[string]string{}
	for _, p := range liveParamSpecs[impl] {
		m[p.Key] = p.Def
	}
	return m
}

// mergeParams overlays the request's p_<key> values over the impl defaults,
// keeping only keys the impl actually exposes (unknown params are ignored).
func mergeParams(impl string, q url.Values) map[string]string {
	m := defaultParams(impl)
	for _, p := range liveParamSpecs[impl] {
		if v := q.Get("p_" + p.Key); v != "" {
			m[p.Key] = v
		}
	}
	return m
}

// paramSig is a stable signature of (impl, params) for re-arm comparison.
func paramSig(impl string, m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(impl)
	for _, k := range keys {
		b.WriteString(";" + k + "=" + m[k])
	}
	return b.String()
}

func liveParamsJSON() string {
	b, _ := json.Marshal(liveParamSpecs)
	return string(b)
}

// --- typed accessors over the string-keyed param map ---

func pStr(m map[string]string, k, def string) string {
	if v, ok := m[k]; ok && v != "" {
		return v
	}
	return def
}
func pInt(m map[string]string, k string, def int) int {
	if v, ok := m[k]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
func pFloat(m map[string]string, k string, def float64) float64 {
	if v, ok := m[k]; ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}
func pBool(m map[string]string, k string, def bool) bool {
	v, ok := m[k]
	if !ok {
		return def
	}
	return v == "on" || v == "true" || v == "1"
}
func pDur(m map[string]string, k string, defMS int) time.Duration {
	return time.Duration(pInt(m, k, defMS)) * time.Millisecond
}

// aesKeyLen maps an encryption value like "aes-256"/"ctr-128"/"gcm-256" to its
// key length in bytes (16/24/32); 0 for "none"/unknown.
func aesKeyLen(enc string) int {
	switch {
	case strings.HasSuffix(enc, "128"):
		return 16
	case strings.HasSuffix(enc, "192"):
		return 24
	case strings.HasSuffix(enc, "256"):
		return 32
	}
	return 0
}
