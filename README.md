# txbench

A deterministic conformance + QoE bench and a live impairment lab for low-latency media transports — **SRT, RIST, and MoQ** — across many implementations, fronted by a single console called **THE BENCH**.

[![CI](https://github.com/zsiec/txbench/actions/workflows/ci.yml/badge.svg)](https://github.com/zsiec/txbench/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

> **Status:** pre-1.0, research tooling. It builds on a small stack of sibling modules (see [Building from source](#building-from-source)) and shells out to optional external tools that degrade gracefully when absent. Flags and output formats may change.

txbench drives real transport stacks through the deterministic [`impair`](https://github.com/zsiec/impair) engine and grades them two ways: a **conformance/QoE matrix** (PASS/WARN/FAIL per implementation × scenario, plus glass-to-glass quality), and a **live lab** where you watch a real stream defend an impaired contribution leg in the browser while you drag loss/jitter faders. The same seed reproduces the same impairment, so a result is a controlled measurement, not a lucky run.

## The implementation matrix

The point of txbench is to put many implementations of the same protocol on the same impaired link and compare how they recover:

| Protocol | Implementations |
|---|---|
| **SRT** | [gosrt](https://github.com/datarhei/gosrt) (Go), [srtgo](https://github.com/zsiec/srtgo) (Go), libsrt (C++, via ffmpeg), [srtrust](https://github.com/zsiec/srtrust) (Rust) |
| **RIST** | [ristgo](https://github.com/zsiec/ristgo) (Go), libRIST (C, reference tools), [ristrust](https://github.com/zsiec/ristrust) (Rust) |
| **MoQ** | [Prism](https://github.com/zsiec/prism) (Go, SRT→MoQ media server), moq-rs (Rust, kixelated/moq) |

The pure-Go implementations run out of the box; the C/C++/Rust ones are optional and discovered at runtime (see [External tools](#external-tools)).

## Features

- **Conformance matrices** — drive each implementation through the deterministic impairment engine and grade it from **wire ground truth** (an oracle that never trusts the stack's self-reported stats): handshake, delivery, ARQ-under-loss, FEC recovery (SMPTE 2022-1), bonding (2022-7).
- **Glass-to-glass QoE** — RIST/SRT contribution into Prism's MoQ delivery, graded on real decoded frames, with bootstrap confidence intervals for the black-box paths.
- **THE BENCH console** — one browser UI over the whole thing: a GRID of verdicts, a CELL drill-down, a LIVE impairment lab, and a COMPOSE scenario authoring view.
- **Live impairment lab** — a real SRT/RIST/MoQ flow through a runtime-mutable relay into the Prism WebCodecs player; drag loss/delay/reorder and watch the picture break and recover, with a per-implementation parameter panel and a real-time **fate strip** that tags each packet interval delivered / ARQ-recovered / FEC-recovered / lost.
- **Deterministic + reproducible** — the impairment schedule is seeded; the SRT/RIST matrices and the Tier-1 paths are bit-deterministic; black-box binaries are reported with confidence intervals.
- **Graceful degradation** — missing external tools (ffmpeg, libRIST, the Rust example binaries, moq-rs, Prism) just skip the cells that need them, with a printed reason.

## Building from source

txbench sits at the top of a small stack of modules. The simplest way to build it today is to check the sibling repos out next to it; `go.mod` points to them with relative `replace` directives:

```
some-dir/
├── txbench/   ← this repo
├── impair/    ← github.com/zsiec/impair
├── ristgo/    ← github.com/zsiec/ristgo
├── srtgo/     ← github.com/zsiec/srtgo
└── gosrt/     ← github.com/datarhei/gosrt
```

```bash
git clone https://github.com/zsiec/txbench
git clone https://github.com/zsiec/impair
git clone https://github.com/zsiec/ristgo
git clone https://github.com/zsiec/srtgo
git clone https://github.com/datarhei/gosrt

cd txbench
go build -o txbench .
```

Requires Go 1.25 or later. For a reproducible, sibling-free build, remove the `replace` directives in `go.mod` and pin published, tagged versions of the four modules instead.

### External tools

Everything beyond the pure-Go implementations is **optional** and located at runtime via an environment variable, falling back to a `~/dev/<repo>` path, and **skipped with a reason if absent** — so a fresh checkout still runs the Go matrices and console:

| Tool | Env var | Default path | Used for |
|---|---|---|---|
| `ffmpeg` / `ffprobe` | _(on `PATH`)_ | — | libsrt leg, QoE legs, filmstrip thumbnails |
| libRIST `ristsender` / `ristreceiver` | `RISTGO_LIBRIST_TOOLS` | `~/dev/librist/build/tools` | reference C RIST |
| ristrust example binaries | `RISTRUST_DIR` | `~/dev/ristrust` | Rust RIST |
| srtrust example binaries | `SRTRUST_DIR` | `~/dev/srtrust` | Rust SRT |
| moq-rs `moq-relay` / `moq-bench` | `MOQ_RS_DIR` | `~/dev/moq/target/debug` | Rust MoQ |
| Prism (`./cmd/prism`, built on demand) + test clip | `PRISM_DIR` | `~/dev/prism` | SRT→MoQ media server, WebCodecs player, QoE |

Build the Rust example binaries with `cargo build --release --examples` in their repos; build libRIST per its instructions. The browser consoles serve cross-origin-isolation headers (COOP/COEP) so the Prism player's WebCodecs/SharedArrayBuffer work.

## Running

A single dominant flag selects the mode. With no flag, txbench runs the SRT GRID matrix (gosrt vs srtgo) to stdout and `results.csv`.

### The console (start here)

```bash
./txbench -console 127.0.0.1:8200
```

Open `http://127.0.0.1:8200` — **THE BENCH**: GRID (the verdict matrix), CELL (drill into one cell), LIVE (the impairment lab), and COMPOSE (author scenarios). It reads/writes artifacts under the `-cockpit-data` directory (default `testdata/`), which ships pre-populated so the console is immediately explorable.

### Modes

| Flag | What it does |
|---|---|
| _(none)_ | SRT throughput/efficiency GRID matrix → stdout + `results.csv` (`-quick`, `-reps N`, `-csv path`, `-recovery`) |
| `-console ADDR` | THE BENCH unified console (the headline UI) |
| `-live ADDR` / `-moqlive ADDR` / `-player ADDR` | standalone live impairment / MoQ-live / embedded-player demos |
| `-builder ADDR` | the Scenario Composer (deterministic fate-strip previews) |
| `-cockpit ADDR` | launch matrix runs from the browser |
| `-transit` / `-rist` / `-ristmain` / `-ristqoe` / `-rist-tier1` | SRT and RIST conformance/QoE artifact runs |
| `-bond` / `-fec` | SMPTE 2022-7 bonding / 2022-1 FEC recovery matrices |
| `-moq` / `-moqrs` / `-moqperf` / `-moqframes` | MoQ (Prism and moq-rs) QoE, performance, and filmstrip runs |
| `-dashboard DIR` | aggregate `matrix.json` artifacts into a self-contained `dashboard.html` |

Common flags: `-cockpit-data DIR` (artifact directory), `-csv PATH`, `-reps N`, `-quick`.

## Architecture

```
  file ─► [impl sender] ─► [ impair relay ] ─► [impl receiver] ─► grade / play
                                  ▲
                          deterministic engine
                       (loss / delay / reorder / FEC-aware)
```

- The deterministic **[impair](https://github.com/zsiec/impair) engine** owns the impairment; txbench's relays apply it to live UDP between a sender and receiver of the implementation under test.
- Library-agnostic `transport` / `benchConn` adapters wrap each Go implementation behind one interface; foreign implementations run as subprocesses driven over stdin/stdout, UDP, or `srt://`/`rist://` URLs.
- A conformance run produces `matrix.json` + a self-contained `matrix.html`; `-dashboard` aggregates the committed artifacts into the grid the console renders.
- The **LIVE** lab swaps the relay's engine at runtime (no reconnect) so the toxic faders are interactive, and reads each in-process receiver's ARQ/FEC/loss counters to drive the fate strip.

## Development

```bash
go build ./...
go vet ./...
go test -race ./...
```

`UPDATE_GOLDEN=1 go test ./...` regenerates the committed golden outputs after an intentional change. Note that a full `go build` requires the sibling modules (see [Building from source](#building-from-source)); CI checks them out alongside this repo.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE)
