# Security Policy

## Scope

txbench is research/benchmark tooling intended for trusted local or lab use. Be
aware of its surface before exposing it:

- The console/cockpit/live modes run **HTTP servers** and the conformance runs
  bind **UDP relays** — bind them to `127.0.0.1` (as the examples do) and do not
  expose them to untrusted networks.
- txbench **shells out** to external tools (ffmpeg, libRIST, Prism, the Rust
  example binaries, moq-rs) located via environment variables; only point those
  variables at binaries you trust.
- The cockpit re-invokes the txbench binary to launch runs from the browser;
  keep that endpoint local.
- Test passphrases in the source (e.g. `perf-harness-secret-passphrase`) are
  fixed localhost-only harness keys, not secrets.

## Reporting a Vulnerability

**Please do NOT open public GitHub issues for security vulnerabilities.**

Instead, report vulnerabilities through [GitHub Security Advisories](https://github.com/zsiec/txbench/security/advisories/new).

Include:
- Description of the vulnerability
- Steps to reproduce
- Potential impact
- Suggested fix (if any)

## Response

- **Acknowledgment**: Within 48 hours
- **Assessment**: Within 7 days
- **Fix target**: Within 30 days for confirmed vulnerabilities

## Supported Versions

Security fixes are applied to the latest release only.
