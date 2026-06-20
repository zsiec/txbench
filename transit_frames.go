package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	irelay "github.com/zsiec/impair/relay"
	iscn "github.com/zsiec/impair/scenario"
)

// framesPerCell is how many thumbnails make up one cell's "what survived" filmstrip.
const framesPerCell = 8

// thumbWidth is the filmstrip thumbnail width (px); height follows the source AR.
const thumbWidth = 200

// cellFrames is one glass-to-glass cell's baked filmstrip: the actual decoded
// thumbnails of what survived the impaired link, plus the delivery context the
// dashboard overlays (audio survival ribbon, delivered %).
type cellFrames struct {
	Thumbs       []string `json:"thumbs"` // base64 JPEG, decode order of surviving footage
	VideoFrames  int      `json:"videoFrames"`
	Keyframes    int      `json:"keyframes"`
	DeliveredPct float64  `json:"deliveredPct"` // surviving video vs the clean baseline
	AudioPct     float64  `json:"audioPct"`     // surviving audio vs the clean baseline (the ribbon)
	AVSkewMs     float64  `json:"avSkewMs"`
}

// framesSidecar is the on-disk shape (matrix dir / frames.json): lib -> scenario
// -> the baked filmstrip. The dashboard loads it alongside matrix.json.
type framesSidecar map[string]map[string]cellFrames

// runMoQFrames bakes the per-cell "what survived" filmstrips for the MoQ-Prism
// glass-to-glass matrix. For each scenario it pulls the real Prism MoQ stream
// through the impaired relay, dumps the received video (moq-sub -dump), and
// decodes evenly-spaced thumbnails with ffmpeg — so a FAIL cell's filmstrip is
// the genuine decoded freeze/macroblock/black of what survived, not a mock.
func runMoQFrames(outDir string) error {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return fmt.Errorf("ffmpeg not found (needed to decode the dumped stream): %w", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	prismDir := prismRoot()
	ts := filepath.Join(prismDir, "test", "harness", "BigBuckBunny_256x144-24fps.ts")
	if !isFile(ts) {
		return fmt.Errorf("Prism media not found at %s; set $PRISM_DIR", ts)
	}
	srvBin, err := goBuild(prismDir, "moq-server", "./cmd/moq-server")
	if err != nil {
		return err
	}
	subBin, err := goBuild(prismDir, "moq-sub", "./cmd/moq-sub")
	if err != nil {
		return err
	}

	srvPort, err := freeUDPPort()
	if err != nil {
		return err
	}
	serverAddr := fmt.Sprintf("127.0.0.1:%d", srvPort)
	srv := exec.Command(srvBin, "-addr", serverAddr, "-stream", "file", "-rate", moqRate, ts)
	if err := srv.Start(); err != nil {
		return fmt.Errorf("moq-server start: %w", err)
	}
	defer killProc(srv)
	if !waitUDPBound(srvPort, 8*time.Second) {
		return fmt.Errorf("moq-server never bound %s", serverAddr)
	}
	time.Sleep(2 * time.Second) // let the demux fill the GOP cache

	sidecar := framesSidecar{"prism-moq": {}}
	var baselineVideo, baselineAudio int
	for si, s := range moqScenarios() {
		cf, err := captureCellFrames(subBin, serverAddr, s.sc, framesPerCell)
		if err != nil {
			fmt.Printf("%-16s -> frames: %v\n", s.name, err)
			continue
		}
		if si == 0 { // clean is the baseline the others are graded against
			baselineVideo, baselineAudio = cf.VideoFrames, cf.AudioFrames
		}
		cf.DeliveredPct = pctOf(cf.VideoFrames, baselineVideo)
		cf.AudioPct = pctOf(cf.AudioFrames, baselineAudio)
		sidecar["prism-moq"][s.name] = cf.public()
		fmt.Printf("%-16s -> %d frames decoded, %d thumbs, delivered %.0f%%, audio %.0f%%\n",
			s.name, cf.VideoFrames, len(cf.Thumbs), cf.DeliveredPct, cf.AudioPct)
	}

	path := filepath.Join(outDir, "frames.json")
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(sidecar); err != nil {
		return err
	}
	fmt.Printf("\nframes sidecar: %s\n", path)
	return nil
}

// captureScratch carries the raw reception alongside the decoded thumbs so the
// caller can compute delivered % against the clean baseline.
type captureScratch struct {
	cellFrames
	AudioFrames int
}

func (c captureScratch) public() cellFrames { return c.cellFrames }

// captureCellFrames pulls the stream through a relay impairing it with sc, dumps
// the surviving video, and decodes up to n evenly-spaced thumbnails.
func captureCellFrames(subBin, serverAddr string, sc iscn.Scenario, n int) (captureScratch, error) {
	eng, err := iscn.Build(sc)
	if err != nil {
		return captureScratch{}, fmt.Errorf("build: %w", err)
	}
	rl, err := irelay.New(eng, serverAddr, nil)
	if err != nil {
		return captureScratch{}, fmt.Errorf("relay: %w", err)
	}
	defer rl.Close()

	dump := filepath.Join(os.TempDir(), fmt.Sprintf("twframes-%s.h264", sc.Name))
	_ = os.Remove(dump)
	defer os.Remove(dump)
	out, err := exec.Command(subBin, "-addr", rl.Addr(), "-stream", "file", "-dur", moqDur, "-dump", dump).Output()
	if err != nil {
		return captureScratch{}, fmt.Errorf("moq-sub: %w", err)
	}
	var st moqStats
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		return captureScratch{}, fmt.Errorf("parse stats: %w", jerr)
	}
	thumbs, err := decodeThumbs(dump, n)
	if err != nil {
		return captureScratch{}, fmt.Errorf("decode: %w", err)
	}
	return captureScratch{
		cellFrames: cellFrames{
			Thumbs:      thumbs,
			VideoFrames: st.VideoFrames,
			Keyframes:   st.KeyFrames,
			AVSkewMs:    round2(st.AVSkewMs),
		},
		AudioFrames: st.AudioFrames,
	}, nil
}

// decodeThumbs decodes the dumped Annex-B stream and returns up to n evenly-spaced
// thumbnails as base64 JPEGs. Error concealment is on, so partial/corrupt GOPs
// surface as real macroblocking rather than a decode failure — that IS the story.
func decodeThumbs(h264Path string, n int) ([]string, error) {
	count := probeFrameCount(h264Path)
	if count <= 0 {
		return nil, nil // nothing survived to decode
	}
	step := count / n
	if step < 1 {
		step = 1
	}
	dir, err := os.MkdirTemp("", "twthumbs")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	// select every `step`-th frame, cap at n, scale to the filmstrip width.
	vf := fmt.Sprintf("select='not(mod(n\\,%d))',scale=%d:-2", step, thumbWidth)
	cmd := exec.Command("ffmpeg", "-v", "error", "-err_detect", "ignore_err", "-i", h264Path,
		"-vf", vf, "-vsync", "vfr", "-frames:v", fmt.Sprint(n), "-q:v", "5",
		filepath.Join(dir, "t_%03d.jpg"))
	if b, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %v: %s", err, b)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "t_*.jpg"))
	sort.Strings(files)
	thumbs := make([]string, 0, len(files))
	for _, fp := range files {
		b, err := os.ReadFile(fp)
		if err != nil {
			continue
		}
		thumbs = append(thumbs, "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(b))
	}
	return thumbs, nil
}

// probeFrameCount counts decodable video frames in the (possibly partial) stream.
func probeFrameCount(h264Path string) int {
	out, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-select_streams", "v:0",
		"-show_entries", "stream=nb_read_frames", "-of", "default=noprint_wrappers=1:nokey=1", h264Path).Output()
	if err != nil {
		return 0
	}
	var c int
	_, _ = fmt.Sscanf(string(out), "%d", &c)
	return c
}

func pctOf(got, baseline int) float64 {
	if baseline <= 0 {
		return 100
	}
	return round2(100 * float64(got) / float64(baseline))
}

// prismDir resolves Prism's checkout (env override, else ~/dev/prism).
func prismRoot() string {
	if d := os.Getenv("PRISM_DIR"); d != "" {
		return d
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "dev", "prism")
	}
	return "prism"
}
