package main

import (
	"testing"

	iscn "github.com/zsiec/impair/scenario"
)

// Every toxic kind must map (with its defaults) to a valid, buildable scenario
// stage — so a live-mutated stack always rebuilds into a real engine and the
// snapshot is always a replayable scenario.
func TestToxicStagesBuild(t *testing.T) {
	for _, kind := range []string{"loss", "ge", "delay", "reorder", "corrupt", "ratelimit"} {
		def := defaultToxic(kind)
		if def == nil {
			t.Fatalf("%s: no defaults", kind)
		}
		tx := toxic{ID: "t1", Kind: kind, Params: def}
		sc := iscn.Scenario{Seed: 1, Pipeline: []iscn.Stage{tx.stage()}}
		if _, err := iscn.Build(sc); err != nil {
			t.Fatalf("%s: built an invalid stage: %v", kind, err)
		}
	}
	// The whole stack (one of each) must also build.
	var stages []iscn.Stage
	for _, kind := range []string{"loss", "ge", "delay", "reorder", "corrupt", "ratelimit"} {
		stages = append(stages, toxic{Kind: kind, Params: defaultToxic(kind)}.stage())
	}
	if _, err := iscn.Build(iscn.Scenario{Seed: 1, Pipeline: stages}); err != nil {
		t.Fatalf("full toxic stack failed to build: %v", err)
	}
}
