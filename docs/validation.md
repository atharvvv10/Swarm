# Validation

All results below were produced on the machine described in [benchmarks.md](benchmarks.md). Commands were run from the repository root unless noted. Only actual observed outcomes are recorded.

## December 2 scheduler follow-up

- `go test ./internal/coordinator -run 'TestSingleDevice' -count=100` passed. The tests cover deterministic worker selection, skipping incompatible workers, waiting for compatibility, and static task reservations.
- `scripts/verify.ps1` passed against the freshly built coordinator, including Go vet, Go tests and race detection, the frontend build, 28 Vitest tests, 20 Playwright tests across four browser profiles, and the operator-auth Playwright test. The npm audit reported zero vulnerabilities.
- `scripts/verify-recovery.ps1` passed locally. Each scheduler completed all 16 tasks with two recoveries and zero sampled mismatches. [Worker-loss results](../web/bench/results/benchmark-mandelbrot-2026-12-02T06-19-32.498Z.json)
- `scripts/verify-full.ps1` passed locally. All eight jobs recomputed 4,096 pixels each with zero mismatches. [Full verification results](../web/bench/results/benchmark-mandelbrot-2026-12-02T06-19-46.299Z.json)

## Automated verification script

```powershell
.\scripts\verify.ps1
```

Result on 2026-11-29: **all checks passed**.

```text
== gofmt check ==
== go vet ==
== go test ==
... all packages passed ...
== go test -race ==
... all packages passed ...
== frontend build ==
frontend build passed; no chunk-size advisory
== frontend unit tests ==
Test Files  5 passed (5)
Tests       27 passed (27)
== install script review ==
No packages with unreviewed install scripts.
== dependency audit ==
found 0 vulnerabilities
== browser end-to-end tests ==
20 passed (5 cases each in Chromium, Firefox, WebKit, mobile-WebKit)
== operator-auth end-to-end test ==
1 passed (Chromium against a coordinator with SWARM_AUTH_TOKEN)
== build release binary ==
All checks passed.
```

## Go

### Build and vet

```powershell
go build ./...
go vet ./...
```

Result: both passed with no diagnostics.

### Tests

```powershell
go test ./... -count=1 -v
```

Result: **56 test functions passed, 0 failed**. Packages with tests:

| Package | Result |
| --- | --- |
| `internal/api` | ok |
| `internal/coordinator` | ok |
| `internal/persistence` | ok |
| `internal/scheduler` | ok |
| `internal/session` | ok |
| `internal/tasks` | ok |
| `internal/transport` | ok |
| `internal/workloads` | ok |

Named coverage includes:

- `TestDistributedJobExecutesAcrossTwoWorkers` — two real WebSocket workers register, receive distinct leases, return verified tiles, and complete a four-tile job. Assertions cover two contributing workers, `task.started` events, zero mismatches, bounded coordinator result-transfer time, accepted result bytes, and CSV report content.
- `TestWorkerLossReassignsLeaseAndCompletesJob` — one worker accepts a lease then disconnects. Assertions cover `task.reassigned`, non-zero task reassign counts, surviving-worker completion, and recovery metrics.
- `TestBatchImageJobExecutesAcrossTwoWorkers` — two WebSocket workers execute a four-tile `checker`/`blur` job with `roundrobin`. Assertions cover two contributing workers, four accepted RGBA tiles, zero mismatches, positive verified units, reconstructed image metadata, tile counts, and CSV report content.
- `TestRESTRejectsCrossRoleCredentials` — participant token is rejected for host REST operations, and unknown workloads return HTTP 400.
- `TestOperatorAuthIsDisabledByDefault` and `TestOperatorTokenGuardsPrivilegedREST` — `/api/config` reports `authRequired`, health and config stay public, unauthenticated and wrong-token bootstrap receive 401 with `WWW-Authenticate: Bearer`, and host reads require both the operator bearer token and the session host token.
- `TestTLSConfigIsReportedAndAppliedToInvites` — `/api/config` reports `tls` and `statePersistence`, HSTS is present, and a session invite uses `https://`.
- `TestEventLimitQueryIsHonoured` — `?limit=1` returns one event and `?limit=0` is rejected.
- `TestSaveAndLoadSnapshot` and `TestLoadRejectsUnsupportedVersionAndTrailingData` — atomic snapshot round-trip, credential persistence, temporary-file cleanup, version rejection, and trailing-data rejection.
- `TestStateSnapshotRestoresTerminalResultsAndFailsInterruptedJobs` — credentials, terminal job state, result bytes, output, and metrics survive restore; interrupted jobs/tasks become `FAILED`, leases are cleared, and event sequencing continues with a `coordinator.restored` event.
- `TestAcquireBackpressuresWithoutDropping` — a client exceeding its 4 msg/s test limit waits for tokens and processes all 8 messages; rate limiting delays frames instead of dropping `TASK_RESULT`, `REQUEST_TASK`, or other critical messages.
- Review regressions — `TestRepeatedWorkerDisconnectionsExhaustRetriesAndFailJob`, `TestFinalTaskFailureTransitionsJobToFailed`, `TestExpiredLeaseIsNotAccepted`, `TestSingleWorkerJobWaitsForSelectedWorker`, `TestConfigValidateRejectsImpossibleValues`, `TestUnknownSchedulerDoesNotMutateStores`, `TestSchedulerCleanupRunsForEveryTerminalState`, `TestTaskFailedRejectsSpoofedSession`, and `TestInvalidSchedulerRejectedWithoutGhostState` cover bounded recovery, terminal cleanup, lease identity, validation, and role separation.
- Second-review regressions — `TestStaticWorkerLossRecoversLeasedAndReservedTasks`, `TestSingleDeviceStaticJobReservesOnlySelectedWorker`, `TestPausedStaticWorkerReservationsMoveToSharedSpill`, and `TestStaticMovesReservationToSpillWhenWorkerBecomesIncompatible` cover the static scheduler corrections. `TestRegistrationOwnsExclusiveConnection`, `TestRegisterRejectsMissingConnection`, `TestStaleConnectionCannotAcceptLeaseAfterOwnershipTransfer`, and `TestRepeatedHelloAndRegistrationCannotChangeWorkerIdentity` cover exclusive ownership and identity guards. `TestSnapshotOmitsCredentialsAndConnectionOwnership` verifies participant-facing state omits secrets.
- Third-review regressions — `TestHeartbeatTimeoutReconnectRejectsStaleSocket` drives heartbeat timeout, reconnection, a stale socket's delayed `HandleClose`, stale `TASK_STARTED`/`TASK_FAILED`, and stale/current heartbeats. `TestFailedAssignmentReturnsStaticReservationToSpill` proves a picked static task is returned to shared spill when the registry has no deliverable current connection. Together with the second-review lease-ownership test, these cover the atomic ownership gate and `ConnectionID`-aware lookup changes.
- `TestMulberry32MatchesBrowserVector` and the matching Vitest vector — Go and JavaScript sample generators agree exactly, fixing a Monte Carlo verification mismatch found by the expanded benchmark matrix.

Unit coverage also includes scheduler kernel compatibility and policy behaviour, session role separation and expiry, task state transitions and lease expiry, workload config validation, deterministic partitioning, corruption detection, reproducible aggregation, FNV-1a vectors, and exact reference pixels for batch-image source/filter combinations.

### Race detector

```powershell
go test -race ./...
```

Result: **passed**. The verification script enables cgo with `CGO_ENABLED=1` and uses the local MinGW GCC installed at `C:\mingw64\bin\gcc.exe`. All test packages passed under the race detector, including the real WebSocket integration tests and state-restore tests.

## Dependency audit

```powershell
cd web
npm install-scripts ls
npm audit --audit-level=moderate
```

Result:

```text
No packages with unreviewed install scripts.
found 0 vulnerabilities
```

Vitest is 5.1.2. The esbuild install script was reviewed and approved explicitly.

## Frontend

### Build

```powershell
cd web
npm run build
```

Result: passed with Vite 6.4.6 and **no chunk-size advisory**.

```text
✓ 2016 modules transformed.
dist/index.html                         0.55 kB │ gzip:   0.34 kB
dist/assets/compute.worker-*.js         5.26 kB
dist/assets/index-*.css                17.88 kB │ gzip:   4.32 kB
dist/assets/index-*.js                230.11 kB │ gzip:  70.89 kB
dist/assets/Benchmarks-*.js            401.12 kB │ gzip: 110.72 kB
✓ built in 3.45s (frozen-source `verify.ps1` run)
```

The Benchmarks page is loaded on demand, so Recharts is not part of the initial bundle. Every emitted chunk is below Vite's 500 kB threshold.

### Unit tests

```powershell
npm test
```

Result with Vitest 5.1.2:

```text
Test Files  5 passed (5)
Tests       27 passed (27)
```

Files cover protocol/client behaviour, deterministic kernels, worker-runtime slot/lease/cancel handling, compute-worker cancellation/progress identity, and operator bearer-header/session-storage behavior. Kernel coverage includes deterministic RGBA tiles, exact Go-matching reference vectors for gradient/checker/noise sources, all five bundled filters, and the Go/JavaScript `mulberry32` vector.

### Browser end-to-end tests

```powershell
npm run test:e2e
```

Result on 2026-11-29:

```text
Running 20 tests using 1 worker
[chromium] 5 passed
[firefox] 5 passed
[webkit] 5 passed
[mobile-webkit] 5 passed
20 passed (3.2 min in the frozen-source run)
```

Projects are Playwright 1.65.1 Chromium (`Desktop Chrome`), Firefox 159.0 (`Desktop Firefox`), WebKit 27.2 (`Desktop Safari`), and WebKit with the `iPhone 13` device profile. These are automated browser-engine checks, not physical mobile hardware.

The first test uses two independent browser contexts in every project and asserts four completed tasks, two distinct workers in assignment events and accepted results, four distinct tile coordinates, zero verification mismatches, bounded coordinator result-transfer time, a `task.started` event, progressive canvas reconstruction, and CSV report content.

The batch-image test also uses two real browser workers in every project. It asserts completed output metadata, four accepted tiles from two distinct workers, filter metadata on every accepted result, zero mismatches, positive verified units, two distinct contributors in metrics, and a visible canvas reconstruction.

The worker-loss test joins two real browser workers in every project, submits a 512x512, tile-128, `maxIter=10000` fractal job through the host REST API, closes one participant context once a task is `RUNNING` on it, and waits for the job to complete. It asserts all 16 tasks complete, zero mismatches, at least one recorded recovery, a `task.reassigned` event, and 16 accepted results.

The cancellation regression starts one real browser participant, cancels a running job, waits for coordinator cancellation acknowledgement, and then submits a second job on the same session. It asserts the second job completes with all four tasks and zero mismatches, proving the browser worker slot remains usable after cancel. It passed in all four browser projects.

A separate LAN-address run started the coordinator with `-lan`, confirmed `/api/config` reported `networkMode=lan` and `lanURL=http://192.168.1.7:8080`, and ran the same four Chromium tests against that address with `SWARM_BASE_URL` set. All 4 passed. This validates the bind/advertise path from the same machine only; it is not a physical multi-device test.

### Operator-auth end-to-end test

```powershell
cd web
npm run test:e2e:auth
```

Result: **1/1 passed**. This suite starts a separate Chromium-only coordinator on port 8090 with `SWARM_AUTH_TOKEN` set. It asserts that unauthenticated `POST /api/sessions` returns 401 with `WWW-Authenticate: Bearer`, that `/api/config` reports `authRequired: true`, that a wrong token is rejected by the host login screen, and that the correct token unlocks host controls. It then creates a session through the UI, joins one real browser worker, submits a four-tile Mandelbrot job through the UI, and verifies completion with zero mismatches using both bearer and host headers.

A CLI smoke check also started the built binary with `SWARM_AUTH_TOKEN` and, separately, with `-auth-token-file`. Both runs reported `authRequired=true`; an unauthenticated session POST returned 401 and an authenticated POST created a session. The token was not logged.

## Real TLS and restart check

A self-signed certificate was generated locally for `localhost` and `127.0.0.1`. The release binary was started with:

```powershell
.\swarm.exe -addr 127.0.0.1:8443 -static web/dist `
  -tls-cert <cert.pem> -tls-key <key.pem> `
  -state-dir <temp-state-dir> -log-level debug
```

Observed with `curl -k`:

```text
GET /api/health -> {"ok":true,"protocol":1,"version":"0.1.0-phase3"}
GET /api/config -> {"bindAddr":"127.0.0.1:8443","lanURL":"","networkMode":"localhost",
                    "protocol":1,"statePersistence":true,"tls":true,"version":"0.1.0-phase3"}
POST /api/sessions -> invite URL begins with https://127.0.0.1:8443/join?
```

The server log confirmed `scheme=https`. A periodic `state.json` snapshot was written, the process was killed, and the binary was restarted with the same flags. Observed after restart:

```text
state restored path=... sessions=1 jobs=0 interrupted=0
GET /api/sessions/SWARM-GHWDMX -> 200 with the original room code and label
GET /api/events?limit=5 -> coordinator.restored: "restored 1 sessions, 0 jobs (0 interrupted)"
Public session JSON did not expose hostToken or participantToken.
```

## Benchmarks

```powershell
.\scripts\benchmark.ps1
```

The preserved pre-fix expanded matrix completed **84 real jobs across 84 fresh sessions** with 1, 2, and 4 Chromium workers:

| Workload | Variants | Jobs |
| --- | --- | ---: |
| `mandelbrot` | 8 (2 schedulers × 2 tile sizes × 2 iteration counts) | 24 |
| `batch-image` | 16 (2 schedulers × 2 tile sizes × 2 sources × 2 filters) | 48 |
| `montecarlo` | 4 (2 schedulers × 2 sample counts) | 12 |

All pre-fix rows reported zero mismatches, zero retries, zero recoveries, and exactly the requested number of contributing workers. Those historical JSON/CSV artifacts were retained.

Post-fix runs on 2026-11-29 repeated the same Mandelbrot configuration with 1 warmup and 5 measured reps per case across all four schedulers and 1/2/4 workers (12 cases), plus a task-size sensitivity matrix, a fault-recovery case, and a LAN-address case. All completed with zero mismatches; the fault case recorded recoveries. Final-source runs added `scripts/verify-recovery.ps1` (worker loss under all four schedulers, `review-recovery-all-schedulers-final.csv`) and `scripts/verify-full.ps1` (`verification=full` under all four schedulers with 1 and 2 browser contexts, `review-full-verification-final.csv`). Both passed with zero mismatches; all 4,096 units were recomputed for each full-verification job. After the third-review corrections, both scripts were re-run on the frozen source: `review-recovery-all-schedulers-third-review.csv` again recorded 16 tasks, 2 recoveries, and 0 mismatches for every scheduler, while `review-full-verification-third-review.csv` again recorded 4,096 recomputed units and 0 mismatches for every one- and two-context job. Current `latest*.csv` files reflect the newest run, while timestamped JSON and `review-*.csv` files preserve all comparison artifacts. Historical artifacts and the earlier `-final` artifacts were not rewritten. Full numbers and environment details are in [benchmarks.md](benchmarks.md).

## Manual/visual checks performed

- Host dashboard created a session and displayed room code, invitation URL, worker readiness, jobs, metrics, and events.
- Participant pages showed explicit consent, calibration, contributing status, active tasks, and pause/resume controls.
- The Jobs page reconstructed both the Mandelbrot fractal and batch-image output from accepted tiles and showed per-worker contribution.
- Opening two invitation URLs produced two distinct worker IDs and two distinct tile owners.
- The Workloads page exposed three workload cards and the batch-image form fields for source and filter selection.
- The batch-image source selector now includes `upload`, with a file picker, preview, hash, and launch gating.
- The Settings page reported the running transport scheme and state-snapshot flag.

## Not validated

- Physical multi-device LAN/WAN runs, real mobile hardware, and real wide-area network conditions. A single-machine LAN-address run and automated Firefox/WebKit/mobile-profile tests were executed, but they do not substitute for separate devices. [docs/physical-runbook.md](physical-runbook.md) provides the procedure; no physical results are claimed.
- Public internet exposure, reverse-proxy deployments, and certificates issued by a public CA.
- Multi-coordinator replication, live migration of running jobs, and resumable execution after coordinator restart.
- Heterogeneous device fleets and network-aware scheduling claims.
- Physical device upload validation remains unmeasured; the upload path is covered by unit and integration tests, but no physical timing or speedup claims are made.
- GPU-accelerated image processing remains out of scope.
