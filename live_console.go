package main

import (
	"net"
	"net/http"
)

// handleLiveStart lazily boots the embedded player — Prism's clean MoQ downlink +
// an IMPAIRED CONTRIBUTION leg in the selected protocol, with the toxic-fader
// control plane — on its own port, and returns its URL for the LIVE mode to
// iframe. ?proto=srt|rist selects the contribution protocol; switching it re-arms
// (tears the session down and reboots with the new protocol). Idempotent and
// pollable: {starting} while booting, {url,proto} once up, {error} on failure.
func (c *cockpit) handleLiveStart(w http.ResponseWriter, r *http.Request) {
	proto := r.URL.Query().Get("proto")
	if !validContribProto(proto) {
		proto = "srt"
	}
	c.liveMu.Lock()
	switch {
	case c.liveURL != "" && c.liveProto == proto:
		url := c.liveURL
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"url": url, "proto": proto})
		return
	case (c.liveURL != "" || c.liveErr != "") && c.liveProto != proto:
		// re-arm onto a different contribution protocol: tear down + reboot.
		old := c.liveSess
		c.liveSess, c.liveURL, c.liveErr, c.liveStarting, c.liveProto = nil, "", "", true, proto
		c.liveMu.Unlock()
		go func() {
			if old != nil {
				old.shutdown()
			}
			c.bootLive(proto)
		}()
		respondJSON(w, map[string]any{"starting": true, "proto": proto})
		return
	case c.liveErr != "":
		e := c.liveErr
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"error": e, "proto": proto})
		return
	case c.liveStarting:
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"starting": true, "proto": c.liveProto})
		return
	}
	c.liveStarting, c.liveProto = true, proto
	c.liveMu.Unlock()
	go c.bootLive(proto)
	respondJSON(w, map[string]any{"starting": true, "proto": proto})
}

// bootLive prepares the player pipeline for proto and serves it on an ephemeral port.
func (c *cockpit) bootLive(proto string) {
	fail := func(msg string) {
		c.liveMu.Lock()
		c.liveErr = msg
		c.liveStarting = false
		c.liveMu.Unlock()
	}
	sess, err := preparePlayerSession(proto)
	if err != nil {
		fail(err.Error())
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		sess.shutdown()
		fail(err.Error())
		return
	}
	go func() { _ = http.Serve(ln, withCOI(playerMux(sess))) }()
	c.liveMu.Lock()
	c.liveURL = "http://" + ln.Addr().String() + "/?stream=demo&embed=1"
	c.liveSess = sess
	c.liveStarting = false
	c.liveMu.Unlock()
}

// shutdownLive tears down the embedded player session (Prism + contribution leg).
func (c *cockpit) shutdownLive() {
	c.liveMu.Lock()
	sess := c.liveSess
	c.liveSess = nil
	c.liveURL = ""
	c.liveMu.Unlock()
	if sess != nil {
		sess.shutdown()
	}
}
