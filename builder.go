package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	iengine "github.com/zsiec/impair/engine"
	iscn "github.com/zsiec/impair/scenario"
)

// runBuilder starts the Scenario Composer: a local authoring server that serves
// the composer UI and a /api/preview endpoint which runs an authored scenario
// through the REAL deterministic engine and returns its realized decision log
// (which packets drop, by which cell; which are delayed and by how much). Same
// scenario + seed -> identical preview, so the author sees the bit-deterministic
// schedule live as they tune parameters.
func runBuilder(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		serveBuilderPage(w, r)
	})
	mux.HandleFunc("/api/examples", builderExamplesHandler)
	mux.HandleFunc("/api/preview", previewHandler)
	fmt.Printf("Scenario Composer: http://%s  (Ctrl-C to stop)\n", addr)
	return http.ListenAndServe(addr, mux)
}

// serveBuilderPage serves the Scenario Composer UI. Shared by -builder and the
// console's COMPOSE mode (mounted there at /compose).
func serveBuilderPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(builderHTML))
}

func builderExamplesHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(iscn.Examples())
}

func previewHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var sc iscn.Scenario
	if err := json.NewDecoder(r.Body).Decode(&sc); err != nil {
		_ = json.NewEncoder(w).Encode(previewResp{Error: "invalid scenario JSON: " + err.Error()})
		return
	}
	n := 256
	if q := r.URL.Query().Get("n"); q != "" {
		if v, err := strconv.Atoi(q); err == nil {
			n = v
		}
	}
	if n < 16 {
		n = 16
	}
	if n > 2048 {
		n = 2048
	}
	_ = json.NewEncoder(w).Encode(buildPreview(sc, n))
}

type fate struct {
	Seq    uint64  `json:"seq"`
	Disp   string  `json:"disp"`             // "FWD" | "DROP"
	OffMs  float64 `json:"offMs,omitempty"`  // FWD: deliver-minus-ingress, ms
	Reason string  `json:"reason,omitempty"` // DROP: dropping cell's name
}

type previewStats struct {
	Forwarded   int     `json:"forwarded"`
	Dropped     int     `json:"dropped"`
	Duplicated  int     `json:"duplicated"`
	Reordered   int     `json:"reordered"`
	DropPct     float64 `json:"dropPct"`
	MeanDelayMs float64 `json:"meanDelayMs"`
	MaxDelayMs  float64 `json:"maxDelayMs"`
}

type previewResp struct {
	OK       bool         `json:"ok"`
	Error    string       `json:"error,omitempty"`
	Packets  int          `json:"packets"`
	Seed     int64        `json:"seed"`
	Stats    previewStats `json:"stats"`
	Fates    []fate       `json:"fates"`
	DropSeqs []uint64     `json:"dropSeqs"`
}

// buildPreview drives n forward-media packets through the scenario's engine and
// records the realized fate of each. It is a pure function of (scenario, n): the
// same inputs produce the same decision log on any machine — the determinism the
// composer surfaces.
func buildPreview(sc iscn.Scenario, n int) previewResp {
	eng, err := iscn.Build(sc)
	if err != nil {
		return previewResp{OK: false, Error: err.Error(), Packets: n, Seed: sc.Seed}
	}
	resp := previewResp{OK: true, Packets: n, Seed: sc.Seed}
	var sumDelay, maxDelay float64
	var lastDeliver int64 = -1
	haveLast := false
	seen := map[uint64]bool{}
	data := []byte{0, 0}
	for k := 0; k < n; k++ {
		at := int64(k) * 1_000_000 // 1 ms spacing
		acts := eng.Handle(iengine.Packet{Data: data, Dir: iengine.C2S}, at)
		recorded := false
		for _, a := range acts {
			if a.Kind == iengine.Drop {
				if !recorded {
					resp.Fates = append(resp.Fates, fate{Seq: a.Seq, Disp: "DROP", Reason: a.Reason})
					resp.DropSeqs = append(resp.DropSeqs, a.Seq)
					resp.Stats.Dropped++
					recorded = true
				}
				continue
			}
			// Forward.
			if seen[a.Seq] {
				resp.Stats.Duplicated++
			}
			seen[a.Seq] = true
			if !recorded {
				offMs := float64(a.DeliverAt-at) / 1e6
				resp.Fates = append(resp.Fates, fate{Seq: a.Seq, Disp: "FWD", OffMs: round2(offMs)})
				resp.Stats.Forwarded++
				sumDelay += offMs
				if offMs > maxDelay {
					maxDelay = offMs
				}
				if haveLast && a.DeliverAt < lastDeliver {
					resp.Stats.Reordered++
				}
				lastDeliver, haveLast = a.DeliverAt, true
				recorded = true
			}
		}
	}
	if resp.Stats.Forwarded > 0 {
		resp.Stats.MeanDelayMs = round2(sumDelay / float64(resp.Stats.Forwarded))
	}
	resp.Stats.MaxDelayMs = round2(maxDelay)
	if n > 0 {
		resp.Stats.DropPct = round2(100 * float64(resp.Stats.Dropped) / float64(n))
	}
	return resp
}

func round2(f float64) float64 {
	return float64(int64(f*100+0.5)) / 100
}
