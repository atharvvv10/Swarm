# Architecture

## Components

```text
Browser host (React)  ---WebSocket--->  Go coordinator  <---WebSocket--- Browser participants
        |                                    |                         |
   REST state/results <------------------- REST API                  Web Workers
                                             |
                                      stores + policies
```

### Coordinator

`internal/coordinator` is the authoritative owner of state. A single `sync.Mutex` serialises transitions for tasks, leases, jobs, worker availability, and recovery. Stores (`tasks`, `jobs`, `cluster`, `session`, `metrics`, `events`) have their own locks for safe concurrent reads by REST/WebSocket API handlers. Lock order is always coordinator mutex first, store lock second; never the reverse.

The coordinator does not parse HTTP or own sockets. It receives validated envelopes from the transport hub through `HandleMessage` and `HandleClose`.

### Transport

`internal/transport` owns WebSocket accept, framing limits, text-frame enforcement, inbound rate limiting with backpressure, and one bounded outbound queue per client. A dedicated writer goroutine drains each queue with a write deadline. If an outbound consumer cannot keep up, its connection is closed instead of blocking coordinator state transitions. Inbound limiting delays message handling rather than dropping frames, so a burst of small tasks cannot strand a lease whose result or work request arrived in the same second.

Identity fields on a client are written only through `SetIdentity`/`SetWorkerID` and read through `Identity()`, preventing races with hub broadcast lookups.

### Stores and policies

- `session`: sessions with `crypto/rand` credentials and TTL expiry; optional export/restore for restart snapshots.
- `cluster`: worker capabilities, heartbeats, calibration, EWMA throughput, slot accounting.
- `tasks`: task state machine, lease IDs/expiry, attempts, results, work views.
- `jobs`: metadata, canonical config, specs, accepted result bytes.
- `events`: append-only bounded event stream used by the UI and reports.
- `metrics`: coordinator-side timing and contribution records.
- `scheduler`: immutable snapshot in, one task ID out; no direct state mutation.
- `persistence`: atomic, versioned, owner-only snapshots of coordinator-owned state; opt-in via `-state-dir`.

`cmd/swarm` optionally configures `crypto/tls` and passes TLS state to the API so invitation URLs and security headers match the listener scheme. The frontend detects `https:` and upgrades WebSockets to `wss:` without extra configuration. An optional operator bearer token is resolved from `SWARM_AUTH_TOKEN`, `-auth-token-file`, or `-auth-token`; `internal/api` wraps privileged REST routes with a constant-time bearer check while leaving health, config, static assets, and the WebSocket upgrade public.

### Workloads

A workload implements: validate/normalise config, partition into deterministic specs, validate result structure, verify a sample, and aggregate accepted results. The coordinator and schedulers are workload-agnostic. Bundled workloads are Mandelbrot, Monte Carlo, and batch image filters.

The Go `Mandelbrot.RenderTile` and `BatchImage.RenderTile` methods and `web/src/workloads/kernels.ts` implement matching deterministic integer kernels. The Go verifier independently recomputes sampled reference pixels, including neighbouring source pixels needed by image filters, so worker-side halo reads do not require transferring image borders. For batch images, `Aggregate` reassembles only accepted tiles into a complete RGBA buffer plus metadata.

### Frontend

- `web/src/state/useSwarm.ts` owns the host socket, REST state refresh, event feed, and optional operator sign-in.
- `web/src/lib/auth.ts` stores the operator token in `sessionStorage` and supplies bearer headers to privileged REST calls.
- `web/src/pages` contains host pages: Overview, Cluster, Workloads, Jobs, Benchmarks, Event Log, Settings, and the operator login gate.
- `web/src/pages/Join.tsx` and `web/src/runtime/WorkerRuntime.ts` implement the participant experience.
- `web/src/workers/compute.worker.ts` executes tasks off the main thread and supports cancellation.
- `web/src/components/FractalCanvas.tsx` is the raster reconstruction component; it places only accepted, verified tiles into Mandelbrot and batch-image output.

Participant identity is a per-tab `sessionStorage` ID. Two tabs using the same invitation URL therefore become two independent workers, while one tab keeps its identity across reloads.

## Data flow for one job

1. Host creates a session; coordinator returns a room code, host token, and participant token.
2. Participants connect, authenticate with the participant token, register an instance ID, advertise capabilities, calibrate, and become READY.
3. Host submits a job with a workload ID, canonical config, scheduler, mode, and verification mode.
4. Workload validates config and produces deterministic task specs; task store receives queued tasks.
5. Workers periodically send `REQUEST_TASK`; coordinator picks one compatible queued task under its mutex and leases it.
6. Worker sends `TASK_STARTED`, computes in a Web Worker, then sends `TASK_RESULT` with base64 bytes and a decimal FNV-1a 64 checksum.
7. Coordinator validates structure, verifies a deterministic sample, stores accepted bytes, emits events, and records coordinator-side timings.
8. When all tasks are accepted, the job completes. The host UI fetches accepted results and reconstructs the output.

## Timing model

All measured durations use coordinator clocks:

- queue: assignment time minus creation time
- assignment: start time minus assignment time
- result transfer: acceptance time minus start time
- verification: monotonic elapsed time inside the verifier
- wall clock: completion time minus job start time

Browser timestamps are used only for RTT display and heartbeats; they are never subtracted across devices to infer compute time.
