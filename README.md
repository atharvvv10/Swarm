# Swarm

**Run one computing job across laptops and phones, right in the browser.**

Swarm splits a job into tasks, sends them to devices that opt in, and assembles the results. If a device drops out, the Go coordinator gives its unfinished work to another browser.

[Watch recovery](#try-the-recovery-demo) · [Run Swarm locally](#quick-start) · [Read the Wi-Fi benchmark](docs/benchmarks.md#laptop-and-phone-over-wi-fi)

## Try the recovery demo

![Swarm recovery demo. Two browser workers start a fractal. Worker A disconnects, Worker B finishes the reassigned tiles, and the job completes.](docs/media/swarm-recovery.gif)

In this capture, Worker A disconnects mid-render. Worker B finishes the two reassigned tiles, and the job completes all 96 tiles with zero sampled verification mismatches. Dashed amber borders show the handoff.

1. Create a session and open the invite in two browser windows or on two devices.
2. Click **Run demo** and watch the tile grid fill in.
3. Close one worker window mid-render and watch the remaining browser finish the job.

On trusted Wi-Fi, start Swarm with `-lan` and use **Copy invite** for the short link or **Show phone QR code** to join from a phone. [Full demo walkthrough](docs/demos.md#quick-recovery-demo)

An early laptop-and-phone test exposed repeated Wi-Fi reconnects. After Swarm stopped sending dashboard history to worker browsers, both devices contributed to 10 consecutive large renders with zero reconnects and zero sampled verification mismatches. [Benchmark results and raw data](docs/benchmarks.md#physical-phone-retest)

## Dashboard

![Swarm host dashboard showing session setup, a Mandelbrot preview, and the workload library.](docs/media/swarm-dashboard.png)

## Workloads

The current build includes three workloads:

- **Mandelbrot** — escape-time rendering partitioned into independently verifiable RGBA tiles.
- **Monte Carlo** — seeded π estimation partitioned into independent sample counts.
- **Batch image filters** — generated or host-uploaded source images filtered in overlapping, halo-aware tiles and reassembled into RGBA output. Uploads are PNG/JPEG, decoded and canonicalised by the coordinator; workers receive only their tile plus a one-pixel halo.

With two devices ready, open **Benchmarks** and click **Run comparison**. Swarm runs the same fractal once on one device and once across devices, then shows both times and each device’s tile count.

## Quick start

Prerequisites: Go 1.24+ and Node.js 22.12+ (see `web/package.json` engines; locked Vitest requires Node 22.12+).

```powershell
# From the repository root in PowerShell
go build -o swarm.exe ./cmd/swarm
cd web
npm ci
npm run build
cd ..
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist -verification sampled
```

Open <http://127.0.0.1:8080>, create a session, then open the invitation URL in one or more other browser tabs or devices. After participants approve and become READY, launch a workload. The host UI reconstructs the image or aggregate from accepted results only.

Use `-lan` to bind to all interfaces and advertise a LAN URL. Only do this on a trusted network.

Optional operational flags:

```powershell
# HTTPS/WSS with operator-supplied certificates
.\swarm.exe -addr 127.0.0.1:8443 -static web/dist -tls-cert cert.pem -tls-key key.pem

# Atomic state snapshots and restart recovery
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist -state-dir .\swarm-state

# Opt-in operator auth for privileged host REST calls
$env:SWARM_AUTH_TOKEN = 'a-long-random-secret-value'
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist
```

The browser then shows an operator login screen before host controls. The operator token is optional; without it the original localhost prototype behavior is unchanged. See [security.md](docs/security.md) and [operations.md](docs/operations.md) for the trust boundary. State files contain bearer tokens and result bytes; protect them accordingly.

## Common commands

```powershell
.\scripts\verify.ps1          # gofmt, go vet, go test, race detector, web build, Vitest, dependency audit, Playwright, release build
.\scripts\verify-recovery.ps1 # worker loss under pull, static, roundrobin, adaptive
.\scripts\verify-full.ps1     # SWARM_VERIFICATION=full under all four schedulers
.\scripts\benchmark.ps1       # real Chromium workers, 1/2/4 workers, writes bench/results
```

Playwright runs Chromium, Firefox, desktop WebKit, and WebKit with an `iPhone 13` profile. `npm run test:e2e:auth` runs a separate Chromium suite with operator authentication. See the [physical-device runbook](docs/physical-runbook.md) for broader hardware testing.

Individual commands:

```powershell
go test ./...
go vet ./...
cd web
npm test
npx playwright install chromium firefox webkit
npm run test:e2e
npm run test:e2e:auth
npm run bench
```

## Repository layout

| Path | Purpose |
| --- | --- |
| `cmd/swarm` | Coordinator binary and CLI flags |
| `internal/protocol` | Versioned JSON envelope and typed payloads |
| `internal/transport` | WebSocket hub, bounded queues, limits, rate limiting with backpressure |
| `internal/coordinator` | Authoritative state transitions, leases, recovery, scheduling calls |
| `internal/cluster` | Worker registry, capabilities, heartbeats, calibration |
| `internal/scheduler` | Pluggable snapshot-based policies |
| `internal/workloads` | Bundled workload definitions, partition/verify/aggregate |
| `internal/verification` | Structural, sampled, and full verification modes |
| `internal/metrics` | Coordinator-side measurements and reports |
| `internal/persistence` | Versioned, atomic state snapshots for restart recovery |
| `internal/api` | REST endpoints and static frontend hosting |
| `web/src` | React host UI, participant runtime, Web Worker kernels |
| `web/e2e` | Real-browser end-to-end validation |
| `web/bench` | Real-browser benchmark runner |
| `docs` | Architecture, protocol, operations, and limitations |

## Documentation

- [Architecture](docs/architecture.md)
- [Wire protocol](docs/protocol.md)
- [Scheduling](docs/scheduling.md)
- [Fault tolerance](docs/fault-tolerance.md)
- [Security](docs/security.md)
- [Operations: TLS, state, replay](docs/operations.md)
- [Benchmark methodology and results](docs/benchmarks.md)
- [Validation](docs/validation.md)
- [Demo script](docs/demos.md)
- [Limitations](docs/limitations.md)
- [Image upload design](docs/image-upload-v2.md)
- [Project status](PROJECT_STATUS.md)
- [Review fixes](REVIEW_FIXES.md)

## Design constraints

- The coordinator is the only writer of tasks, leases, jobs, and worker availability.
- Schedulers receive immutable snapshots and never mutate state directly.
- Participants run only bundled kernels in Web Workers after explicit consent.
- Result checksums detect transport/corruption; sampled recomputation checks correctness.
- All timings in reports come from coordinator clocks, never from subtracting device timestamps.
- No simulated workers, fabricated metrics, or fake distributed execution exist in this codebase.
