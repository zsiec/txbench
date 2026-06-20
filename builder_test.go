package main

import (
	"reflect"
	"testing"

	iscn "github.com/zsiec/impair/scenario"
)

// The composer's preview is a pure function of (scenario, n): a droplist drops
// exactly its seqs, a clean pipeline forwards all, and an invalid scenario
// surfaces the real engine validation error — never a panic.
func TestBuildPreview(t *testing.T) {
	dl := buildPreview(iscn.Scenario{Seed: 1,
		Pipeline: []iscn.Stage{{DropList: &iscn.DropListParams{Seqs: []uint64{3, 7, 8}}}}}, 32)
	if !dl.OK {
		t.Fatalf("droplist scenario: %s", dl.Error)
	}
	if dl.Stats.Dropped != 3 || !reflect.DeepEqual(dl.DropSeqs, []uint64{3, 7, 8}) {
		t.Fatalf("droplist: dropped=%d seqs=%v, want 3 [3 7 8]", dl.Stats.Dropped, dl.DropSeqs)
	}

	clean := buildPreview(iscn.Scenario{Seed: 1, Pipeline: []iscn.Stage{{Delay: &iscn.DelayParams{BaseMs: 10}}}}, 32)
	if clean.Stats.Dropped != 0 || clean.Stats.Forwarded != 32 {
		t.Fatalf("clean: dropped=%d forwarded=%d, want 0/32", clean.Stats.Dropped, clean.Stats.Forwarded)
	}

	bad := buildPreview(iscn.Scenario{Pipeline: []iscn.Stage{{}}}, 16) // empty stage
	if bad.OK || bad.Error == "" {
		t.Fatal("empty stage should be invalid with an error, not OK")
	}
}

// The preview is bit-deterministic: same scenario + n => identical decision log.
func TestBuildPreviewDeterministic(t *testing.T) {
	sc := iscn.Examples()["lossy-burst"]
	a, b := buildPreview(sc, 256), buildPreview(sc, 256)
	if a.Stats != b.Stats || !reflect.DeepEqual(a.DropSeqs, b.DropSeqs) {
		t.Fatalf("preview not deterministic:\n  a=%+v %v\n  b=%+v %v", a.Stats, a.DropSeqs, b.Stats, b.DropSeqs)
	}
	if a.Stats.Dropped == 0 {
		t.Fatal("lossy-burst should drop some packets (preview not exercising loss)")
	}
}
