# Contributing to txbench

Thanks for your interest in contributing to txbench!

## Building

txbench builds on a small stack of sibling modules. Check them out next to this
repo (`impair`, `ristgo`, `srtgo`, `gosrt`) as described in the
[README](README.md#building-from-source) — `go.mod` points to them with relative
`replace` directives — then `go build .`. The pure-Go paths run without any
external tools; the C/C++/Rust legs are optional and skip themselves when their
tool isn't found.

## Bug Reports

Please open a [GitHub issue](https://github.com/zsiec/txbench/issues) with:

- Go version (`go version`)
- Operating system and architecture
- The mode/flag you ran (e.g. `-console`, `-rist`)
- Which external tools were present (ffmpeg, libRIST, Prism, …), if relevant
- Minimal reproduction steps and expected vs. actual behavior

## Pull Requests

1. Fork the repository
2. Create a feature branch (`git checkout -b feature/my-change`)
3. Make your changes
4. Run the gauntlet below
5. Commit with a clear message
6. Open a pull request

```bash
gofmt -l .                       # must print nothing
go vet ./...
go build ./...
go test -race -count=1 ./...
```

Keep changes focused — one feature or fix per PR.

## Notes

- **Determinism.** The impairment schedule is seeded; tests with committed
  goldens enforce reproducibility. If you intentionally change graded behavior,
  regenerate goldens with `UPDATE_GOLDEN=1 go test ./...` and call it out in the
  PR.
- **Graceful degradation is a feature.** New external-tool integrations must
  locate the tool via an env var (with a sensible fallback) and **skip with a
  printed reason** when it's absent — never hard-fail the whole run.
- **The console** serves cross-origin-isolation headers (COOP/COEP) required by
  the Prism player's WebCodecs/SharedArrayBuffer; preserve them on any new
  player-serving route.
- The impairment itself lives in [impair](https://github.com/zsiec/impair);
  changes to loss/delay/FEC *modeling* usually belong there, not here.

## License

By contributing, you agree that your contributions will be licensed under the [MIT License](LICENSE).
