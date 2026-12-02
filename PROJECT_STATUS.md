# Project status

**Date:** 2026-12-02  
**Phase:** Phase 3 with the live recovery demo, QR invites, and Wi-Fi benchmark results

Single-worker jobs now select compatible workers in registration order at submission. Assignment rolls back when the client queue cannot accept the message. The verification script builds the coordinator before browser tests, and the fault-recovery benchmark identifies browser contexts by join order.

## Release readiness

- The December 2 source passed the full verification script, both all-scheduler benchmark checks, and 100 repeats of the single-device scheduler regression checks. See [validation](docs/validation.md#december-2-scheduler-follow-up).
- The November 29 baseline passed `scripts/verify.ps1`, `scripts/verify-recovery.ps1`, and `scripts/verify-full.ps1`. See [docs/validation.md](docs/validation.md) for the recorded baseline results.
- The December 2 [Wi-Fi benchmark](docs/benchmarks.md#laptop-and-phone-over-wi-fi) covers one laptop and one phone. Repeated large jobs exposed reconnects, and the laptop completed the affected renders. Use the [physical-device runbook](docs/physical-runbook.md) for wider hardware and network coverage.

## What is implemented

| Area | Status | Notes |
| --- | --- | --- |
| Go coordinator | Done | Single authoritative mutex; stores have their own locks; bounded outbound queues |
| WebSocket transport | Done | `github.com/coder/websocket`, JSON envelopes, text frames only, limits, and inbound rate limiting with backpressure |
| REST API | Done | Session creation, state, job submit/cancel, results, CSV/JSON reports, health/config, bounded event replay |
| Host read protection | Done | State, results, reports, and event replay require `X-Swarm-Host-Token`; opt-in operator bearer auth adds `Authorization` on privileged REST routes |
| Static hosting | Done | Compiled React app served by the Go binary with path-traversal protection and CSP headers |
| Session roles | Done | Host and participant tokens are separate; constant-time token comparison |
| Worker identity | Done | Per-browser-tab instance ID prevents two participants sharing one worker |
| Worker lifecycle | Done | Register, capabilities, calibration, ready, pause/resume, heartbeat, disconnect |
| Schedulers | Done | `pull`, `static`, `roundrobin`, `adaptive`; kernel-aware and slot-aware; no dynamic repartitioning or network-aware claims |
| Leases/recovery | Done | Lease expiry, disconnect recovery, bounded attempts, reassign events, terminal cleanup |
| Verification | Done | Structural, sampled, and full modes; checksum plus deterministic reference recomputation |
| Metrics | Done | Coordinator-side wall clock, queue, assignment, result-transfer, verification, per-worker work |
| Workloads | Done | Mandelbrot, seeded Monte Carlo, and batch image filters with generated or host-uploaded PNG/JPEG inputs. JavaScript kernels mirror Go kernels. |
| TLS | Done | Optional `-tls-cert`/`-tls-key`; TLS 1.2 minimum, HSTS, HTTPS invites, automatic WSS |
| State snapshots | Done | Optional `-state-dir`; atomic versioned snapshots every 5 s and on shutdown; credential-safe public API |
| Restart recovery | Done | Terminal jobs/results/credentials/events restore; interrupted jobs fail instead of silently resuming |
| Host UI | Done | Overview, Cluster, Workloads, Jobs, Benchmarks, Event Log, Settings |
| Participant UI | Done | Explicit consent, resource profile, pause/resume, live worker telemetry |
| Frontend tests | Done | Vitest protocol/kernel/runtime/worker/auth tests, Playwright 20 tests across four browser profiles (including cancellation), plus 1 operator-auth Chromium test |
| Go tests | Done | Race detector and WebSocket integration coverage for execution, recovery, batch images, auth, TLS config, state restore, transport backpressure, worker ownership, delivery rollback, and scheduling |
| Benchmarks | Done | Preserved 84-job pre-fix matrix; post-fix repeated matrix, task-size sensitivity, all-scheduler fault recovery, all-scheduler full verification, and LAN-address cases executed |
| Dependency hygiene | Done | `npm audit` reports 0 vulnerabilities; all install scripts reviewed |
| Build output | Done | Code-split frontend; no Vite chunk-size advisory |
| Release hygiene | Done | MIT `LICENSE`, GitHub Actions CI parity, Node engine constraint, hardened `.gitignore` |
| Documentation | Done | Architecture, protocol, scheduling, fault tolerance, security, operations, benchmarks, validation, physical-device runbook, demos, limitations, and review fixes |

## November 29 baseline validation

- `scripts/verify.ps1` — passed end to end, including gofmt, vet, Go tests, race detection, web build, Vitest, install-script review, dependency audit, Playwright, and release build.
- `go build ./...`, `go vet ./...`, `go test ./...` — passed; **56 Go test functions**.
- `go test -race ./...` — passed with cgo enabled and the local MinGW toolchain.
- `npm run build` — passed with Vite 6.4.6; no chunk-size warning.
- `npm test` — 5 files, **27 tests** passed.
- `npm run test:e2e` — **20 tests** passed across Chromium, Firefox, WebKit Desktop Safari profile, and WebKit `iPhone 13` profile, including worker-loss recovery and cancellation reuse.
- `npm run test:e2e:auth` — **1 test** passed against a coordinator with `SWARM_AUTH_TOKEN`, including a real four-tile browser job and rejection of a wrong token.
- `npm audit --audit-level=moderate` — 0 vulnerabilities; `npm install-scripts ls` reports no unreviewed scripts.
- Real HTTPS run with a self-signed certificate — health, config, HTTPS invitation URL, and `scheme=https` confirmed.
- Real restart with `-state-dir` — session and credentials restored; `coordinator.restored` event emitted; public JSON did not expose tokens.
- Preserved pre-fix benchmark matrix — **84 jobs**, zero mismatches, zero retries, zero recoveries, exact requested worker contribution in every row.
- Post-fix benchmark matrix — 12 Mandelbrot cases with 1 warmup and 5 measured reps each; all zero mismatches. Medians ranged from 68.78 ms to 94.75 ms; more workers were not consistently faster.
- Fault-injection benchmark — 2 workers, first context closed after assignment, 5 measured reps; all jobs completed with 2 recoveries per rep and zero mismatches.
- `scripts/verify-recovery.ps1` — passed again on the frozen source: worker loss under `pull`, `static`, `roundrobin`, and `adaptive`; every job completed 16 tasks with 2 recoveries and zero mismatches (`review-recovery-all-schedulers-third-review.csv`; earlier final rows remain in `review-recovery-all-schedulers-final.csv`).
- `scripts/verify-full.ps1` — passed again on the frozen source: `verification=full` for all four schedulers with 1 and 2 browser contexts; all 4,096 units recomputed per job with zero mismatches (`review-full-verification-third-review.csv`; earlier final rows remain in `review-full-verification-final.csv`).
- LAN-address validation — coordinator started with `-lan`, `/api/config` reported `networkMode=lan` and the advertised LAN URL, 4 Chromium e2e tests passed against that address, and a 2-case benchmark completed with zero mismatches (`review-lan-address.csv`). Same machine only, not physical multi-device.
- Operator-auth CLI smoke — env-token and `-auth-token-file` runs reported `authRequired=true`; unauthenticated session creation returned 401 and authenticated creation succeeded. Token was not logged.
- `swarm.exe` release build — passed.

Full command output and exact test counts are in [docs/validation.md](docs/validation.md). Measured numbers and artifact names are in [docs/benchmarks.md](docs/benchmarks.md). Operational semantics are in [docs/operations.md](docs/operations.md). Fix-by-fix evidence is in [REVIEW_FIXES.md](REVIEW_FIXES.md).

## Toolchain notes

- Race detection is enabled in `scripts/verify.ps1` with `CGO_ENABLED=1`. The installed MinGW GCC is copied to `C:\mingw64` because GCC fails when its own library paths contain spaces.
- Vitest 5.1.2 replaced the vulnerable 2.x tree; `npm audit` is clean.
- The Benchmarks page is lazily loaded so Recharts is emitted as a separate chunk and is not part of the initial bundle.
- The expanded benchmarks exposed a real Go/JavaScript `mulberry32` precedence mismatch; both sides now share an exact numeric vector test.
- Inbound WebSocket rate limiting now applies backpressure instead of dropping frames. The 32 px tile matrix shows this is a measured throughput trade-off for very small tasks.

## Pending validation and known limits

- Physical multi-device LAN/WAN validation has not been executed; a single-machine LAN-address run and automated browser-engine profiles are the closest evidence available here. `docs/physical-runbook.md` defines the repeatable procedure and records no results.
- Real mobile hardware, heterogeneous fleets, and wide-area network placement remain pending.
- Operator auth is a shared bearer secret, not per-user identity, rotation, or an audit trail; host-token protection remains a capability check. Public exposure still needs TLS, network policy, and a stronger identity layer.
- Active jobs fail on coordinator restart instead of resuming; persistence covers terminal results, credentials, and events.
- No dynamic task repartitioning, preemption of running tasks, or network-aware scheduling is implemented.

## Future work beyond the current release

1. Add multi-coordinator replication and leader election if a highly available control plane is needed.
2. Add resumable active jobs after restart by persisting scheduler assignment state and reconnecting workers.
3. Broaden physical-network and hardware validation beyond one machine and automated browser profiles.

## Non-goals for this release

- Public internet exposure without TLS, network policy, and an access-control layer in addition to host capability and optional operator bearer tokens
- Arbitrary user-supplied JavaScript/WASM execution
- Multi-coordinator clustering, cloud deployment, or automatic certificate provisioning
- Resumable leases after coordinator restart, binary result transport, GPU scheduling, or Byzantine-tolerant verification
