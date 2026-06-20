package main

import (
	"net"
	"net/http"
)

// handleLiveStart lazily boots the embedded player — Prism's real WebCodecs video
// flowing through a swappable-engine relay, with the toxic-fader control plane —
// on its own port, and returns its URL for the console's LIVE mode to iframe.
// Idempotent and pollable: {starting:true} while booting, {url} once up, {error}
// on failure. The browser then connects its WebTransport THROUGH the relay, so
// dragging a fader freezes and desyncs the actual rendered picture.
func (c *cockpit) handleLiveStart(w http.ResponseWriter, r *http.Request) {
	c.liveMu.Lock()
	switch {
	case c.liveURL != "":
		url := c.liveURL
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"url": url})
		return
	case c.liveErr != "":
		e := c.liveErr
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"error": e})
		return
	case c.liveStarting:
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"starting": true})
		return
	}
	c.liveStarting = true
	c.liveMu.Unlock()
	go c.bootLive()
	respondJSON(w, map[string]any{"starting": true})
}

// bootLive prepares the player pipeline and serves it on an ephemeral port.
func (c *cockpit) bootLive() {
	fail := func(msg string) {
		c.liveMu.Lock()
		c.liveErr = msg
		c.liveStarting = false
		c.liveMu.Unlock()
	}
	sess, err := preparePlayerSession()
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

// shutdownLive tears down the embedded player session (Prism + push + relay).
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
