package main

import (
	"runtime"
	"sort"
	"syscall"
	"time"
)

// resourceSnapshot captures process-wide CPU and allocation counters at a point
// in time. Runs are executed strictly sequentially so deltas are attributable to
// the library under test (plus the identical harness overhead on both sides).
type resourceSnapshot struct {
	wall      time.Time
	cpuUser   time.Duration
	cpuSys    time.Duration
	allocByte uint64 // cumulative bytes allocated (MemStats.TotalAlloc)
	mallocs   uint64 // cumulative heap objects allocated (MemStats.Mallocs)
	numGC     uint32
}

func tv(t syscall.Timeval) time.Duration {
	return time.Duration(t.Sec)*time.Second + time.Duration(t.Usec)*time.Microsecond
}

func snapResources() resourceSnapshot {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return resourceSnapshot{
		wall:      time.Now(),
		cpuUser:   tv(ru.Utime),
		cpuSys:    tv(ru.Stime),
		allocByte: ms.TotalAlloc,
		mallocs:   ms.Mallocs,
		numGC:     ms.NumGC,
	}
}

// resourceDelta is the difference between two snapshots over a run.
type resourceDelta struct {
	wall      time.Duration
	cpu       time.Duration // user+sys
	allocByte uint64
	mallocs   uint64
	gcCycles  uint32
}

func (a resourceSnapshot) since(b resourceSnapshot) resourceDelta {
	return resourceDelta{
		wall:      a.wall.Sub(b.wall),
		cpu:       (a.cpuUser - b.cpuUser) + (a.cpuSys - b.cpuSys),
		allocByte: a.allocByte - b.allocByte,
		mallocs:   a.mallocs - b.mallocs,
		gcCycles:  a.numGC - b.numGC,
	}
}

// latencyStats summarizes a set of one-way delivery latencies.
type latencyStats struct {
	count          int
	p50, p99, max  time.Duration
	mean           time.Duration
}

func summarizeLatencies(samples []time.Duration) latencyStats {
	if len(samples) == 0 {
		return latencyStats{}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	var sum time.Duration
	for _, s := range samples {
		sum += s
	}
	pick := func(q float64) time.Duration {
		idx := int(q * float64(len(samples)-1))
		if idx < 0 {
			idx = 0
		}
		return samples[idx]
	}
	return latencyStats{
		count: len(samples),
		p50:   pick(0.50),
		p99:   pick(0.99),
		max:   samples[len(samples)-1],
		mean:  sum / time.Duration(len(samples)),
	}
}

// mbps converts a byte count over a duration into megabits per second.
func mbps(bytes uint64, d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return float64(bytes) * 8 / 1e6 / d.Seconds()
}

// perGB normalizes a count to "per gigabyte of delivered goodput".
func perGB(count uint64, bytes uint64) float64 {
	if bytes == 0 {
		return 0
	}
	return float64(count) / (float64(bytes) / 1e9)
}
