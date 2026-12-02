# Limitations

## Scope

This is a working distributed compute prototype, not a production cluster manager. It intentionally has no cloud dependency, paid API, Docker/Kubernetes requirement, or arbitrary remote code execution.

## Operational limitations

- **Persistence is opt-in and single-node.** Without `-state-dir`, a restart loses everything. With it, terminal results and credentials survive, but active jobs are failed rather than resumed.
- **Workers are not durable.** Participant sockets, leases, and scheduler-internal assignment maps do not survive a restart; workers must rejoin.
- **Single coordinator.** There is no replication, leader election, or failover. The coordinator is a single point of failure.
- **TLS is opt-in.** The binary serves plain HTTP unless `-tls-cert` and `-tls-key` are supplied. Certificates are operator-managed; there is no ACME or renewal.
- **Capability and shared-secret protection, not internet-grade access control.** Host REST endpoints require `X-Swarm-Host-Token`; an optional operator bearer token can also gate privileged REST bootstrap and reads. There are no per-user accounts, per-user permissions, or audit-grade access logs. Add a reverse proxy/network policy before any public exposure.
- **Bounded event replay.** The coordinator keeps a bounded event ring and `/api/events` caps `limit` at 1000; this is resynchronisation, not an unbounded audit log.
- **State files contain secrets.** Snapshots include bearer tokens and result bytes and rely on filesystem permissions. Do not commit or share them.
- **`-lan` is trusted-network only.** It binds to all interfaces and advertises a LAN URL.

## Security limitations

- **Sampled verification is probabilistic.** A determined participant could craft output that matches sampled pixels but differs elsewhere. `full` reduces but does not eliminate this without redundant execution.
- **No Byzantine consensus.** There is no quorum, reputation, slashing, or cryptographic proof of computation.
- **Bearer URL.** The invitation URL contains a participant capability token. Anyone with it can join.
- **Shared operator token.** When enabled, one bearer secret gates host REST access; it does not identify individual operators or rotate itself.
- **Session-wide state is visible to participants.** `SESSION_STATE` omits credentials, connection IDs, and lease IDs, but participants in the same session can still observe its workers, jobs, metrics, and events. It is not a confidential per-participant view.

## Workload limitations

- Only bundled workloads are accepted: `mandelbrot`, `montecarlo`, and `batch-image`.
- Task kernels are fixed JavaScript/Go mirrors. No user-supplied JavaScript or WASM modules are executed.
- Mandelbrot and batch-image output is RGBA bytes via base64 in JSON. Binary WebSocket result frames are not implemented.
- Monte Carlo covers a single seeded π estimator; it is not a general statistical framework.
- Batch images may use generated `gradient`, `checker`, and `noise` sources, or one host-uploaded PNG/JPEG. Uploaded sources are split into per-tile fragments before scheduling and are not available when state persistence is enabled. There is no arbitrary filter chain or GPU pipeline.
- Batch image inputs are bounded to 12 megapixels and 4096 tiles; tile size is limited to 32–512 px.

## Scheduling limitations

- No preemption. A running task is recovered only when its lease expires or its worker disconnects.
- One task is assigned per `REQUEST_TASK`; assignment is event-driven with a 3 s fallback, but tiny tasks are bounded by the 120 messages/second per-client backpressure limit. In the local matrix, 32 px tiles were far slower on one worker than 64/128 px tiles for this reason.
- `adaptive` uses an EWMA from accepted results, which needs some completed work before it differentiates workers. With equal-sized tasks and similar workers it showed no measured advantage locally.
- No dynamic task repartitioning or network-aware placement is implemented.
- Paused workers stop requesting work but may finish already-running tasks under the `finish` policy.

## Frontend limitations

- The participant runtime pauses when the tab is hidden. This is deliberate for resource courtesy, but it means background tabs do not contribute.
- `navigator.hardwareConcurrency` is only a hint; worker counts are capped by profile and a hard maximum of 16.
- The UI assumes a modern browser with Web Workers, WebSockets, `crypto.randomUUID` or equivalent fallback, and Canvas 2D.

## Validation limitations

- Browser tests now cover headless Chromium, Firefox, WebKit Desktop Safari profile, and WebKit with an `iPhone 13` profile. Real mobile hardware is not validated; automated profiles do not substitute for devices.
- Benchmarks are single-machine measurements with repeated runs and coordinator-reported timings. The main matrices used loopback; a separate `-lan` run used the machine's LAN address from the same host. Physical multi-device LAN/WAN and real wide-area conditions remain pending. Neither should be generalised to other hardware or networks. Use [docs/physical-runbook.md](physical-runbook.md) for the unexecuted multi-device procedure; it contains no results.
