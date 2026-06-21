package main

import (
	"net"
	"net/http"
)

// handleLiveStart lazily boots the embedded player — Prism's clean MoQ downlink +
// an IMPAIRED leg run by the selected implementation, with the toxic-fader control
// plane — on its own port, and returns its URL for the LIVE mode to iframe.
// ?impl=gosrt|srtgo|ristgo|prism selects the implementation; switching it re-arms
// (tears the session down and reboots). Idempotent and pollable: {starting} while
// booting, {url,impl} once up, {error} on failure.
func (c *cockpit) handleLiveStart(w http.ResponseWriter, r *http.Request) {
	impl := r.URL.Query().Get("impl")
	if !validImpl(impl) {
		impl = "gosrt"
	}
	c.liveMu.Lock()
	switch {
	case c.liveURL != "" && c.liveImpl == impl:
		url := c.liveURL
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"url": url, "impl": impl})
		return
	case (c.liveURL != "" || c.liveErr != "") && c.liveImpl != impl:
		// re-arm onto a different implementation: tear down + reboot.
		old := c.liveSess
		c.liveSess, c.liveURL, c.liveErr, c.liveStarting, c.liveImpl = nil, "", "", true, impl
		c.liveMu.Unlock()
		go func() {
			if old != nil {
				old.shutdown()
			}
			c.bootLive(impl)
		}()
		respondJSON(w, map[string]any{"starting": true, "impl": impl})
		return
	case c.liveErr != "":
		e := c.liveErr
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"error": e, "impl": impl})
		return
	case c.liveStarting:
		c.liveMu.Unlock()
		respondJSON(w, map[string]any{"starting": true, "impl": c.liveImpl})
		return
	}
	c.liveStarting, c.liveImpl = true, impl
	c.liveMu.Unlock()
	go c.bootLive(impl)
	respondJSON(w, map[string]any{"starting": true, "impl": impl})
}

// bootLive prepares the player pipeline for impl and serves it on an ephemeral port.
func (c *cockpit) bootLive(impl string) {
	fail := func(msg string) {
		c.liveMu.Lock()
		c.liveErr = msg
		c.liveStarting = false
		c.liveMu.Unlock()
	}
	sess, err := preparePlayerSession(impl)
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

// shutdownLive tears down the embedded player session (Prism + impaired leg).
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
