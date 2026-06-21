package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

// withCOI marks every response cross-origin isolated (COOP/COEP) so the embedded
// Prism player can use SharedArrayBuffer (its WebCodecs workers require it). The
// console and the player BOTH need it for the player to be isolated inside the
// console's cross-origin iframe; CORP:cross-origin lets the console embed it.
func withCOI(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		hd.Set("Cross-Origin-Embedder-Policy", "require-corp")
		hd.Set("Cross-Origin-Resource-Policy", "cross-origin")
		h.ServeHTTP(w, r)
	})
}

// runConsole serves THE BENCH — the unified console that fuses the six -flag UIs
// into one broadcast-instrument desk. It reuses the cockpit's run-launcher API
// verbatim, but at "/" it serves the SHELL (rail + stage + transport bar) with the
// Signal-Bench dashboard mounted as the GRID mode rather than the bare dashboard.
// The legacy -cockpit/-dashboard remain; -console is the richer front door.
func runConsole(addr, dataDir string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate self: %w", err)
	}
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	c := &cockpit{dataDir: dataDir, self: self}
	mux := http.NewServeMux()
	mux.HandleFunc("/", c.serveConsole)
	mux.HandleFunc("/api/run/targets", c.handleTargets)
	mux.HandleFunc("/api/run", c.handleRun)
	mux.HandleFunc("/api/run/status", c.handleStatus)
	mux.HandleFunc("/api/live/start", c.handleLiveStart)
	mux.HandleFunc("/api/live/params", c.handleLiveParams)
	mux.HandleFunc("/api/compare/start", c.handleCompareStart)
	mux.HandleFunc("/api/compare/toxics", c.handleCompareToxics)
	mux.HandleFunc("/api/compare/toxics/", c.handleCompareToxic)
	// COMPOSE mode: the Scenario Composer (deterministic fate-strip preview),
	// mounted same-origin so the iframe's /api/preview calls just work.
	mux.HandleFunc("/compose", serveBuilderPage)
	mux.HandleFunc("/api/examples", builderExamplesHandler)
	mux.HandleFunc("/api/preview", previewHandler)
	// tear the embedded live player (Prism + push + relay) down on exit
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); c.shutdownLive(); os.Exit(0) }()
	fmt.Printf("THE BENCH console: http://%s  (Ctrl-C to stop)\n", addr)
	fmt.Println("  modes: grid · cell · live · theater · compose · run")
	return http.ListenAndServe(addr, withCOI(mux))
}

// serveConsole regenerates the dashboard from current artifacts, slices it into
// its CSS / data-island / body / IIFE parts, and assembles the shell around them.
func (c *cockpit) serveConsole(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if err := runDashboard(c.dataDir); err != nil {
		http.Error(w, "regenerate dashboard: "+err.Error(), http.StatusInternalServerError)
		return
	}
	raw, err := os.ReadFile(filepath.Join(c.dataDir, "dashboard.html"))
	if err != nil {
		http.Error(w, "read dashboard: "+err.Error(), http.StatusInternalServerError)
		return
	}
	page, err := assembleShell(string(raw))
	if err != nil {
		http.Error(w, "assemble shell: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

// assembleShell embeds the standalone Signal-Bench dashboard into the console
// shell as the GRID mode — without an iframe. It pulls four parts out of the
// generated page: the <style> block, the JSON data island, the <body> inner
// (everything before the render IIFE), and the IIFE itself. The dashboard's
// render script then targets #sections / #compare / #readout, which now live
// inside the GRID stage panel, so it Just Works against the shared DOM.
func assembleShell(dash string) (string, error) {
	css := between(dash, "<style>", "</style>")
	island := slice(dash, `<script type="application/json" id="tw-data">`, "</script>", true)
	bodyOpen := strings.Index(dash, "<body>")
	iife := strings.LastIndex(dash, "<script>") // exact tag — the island uses <script type=...>
	scriptEnd := strings.LastIndex(dash, "</script>")
	if css == "" || island == "" || bodyOpen < 0 || iife < 0 || scriptEnd <= iife {
		return "", fmt.Errorf("dashboard layout not recognized (css=%d island=%d body=%d iife=%d)", len(css), len(island), bodyOpen, iife)
	}
	body := dash[bodyOpen+len("<body>") : iife]
	script := dash[iife+len("<script>") : scriptEnd]
	return strings.NewReplacer(
		"__ISLAND__", island,
		"__DASHCSS__", css,
		"__SHELLCSS__", shellCSS,
		"__RAIL__", shellRail,
		"__DASHBODY__", body,
		"__MODES__", shellModes,
		"__DASHSCRIPT__", script,
		"__SHELLJS__", shellJS,
	).Replace(shellPage), nil
}

// between returns the text strictly between the first open and the next close.
func between(s, open, close string) string {
	i := strings.Index(s, open)
	if i < 0 {
		return ""
	}
	i += len(open)
	j := strings.Index(s[i:], close)
	if j < 0 {
		return ""
	}
	return s[i : i+j]
}

// slice returns the substring from open through close; if inclusive, the
// delimiters are kept (used to carry the data island over whole).
func slice(s, open, close string, inclusive bool) string {
	i := strings.Index(s, open)
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i+len(open):], close)
	if j < 0 {
		return ""
	}
	end := i + len(open) + j + len(close)
	if inclusive {
		return s[i:end]
	}
	return s[i+len(open) : i+len(open)+j]
}
