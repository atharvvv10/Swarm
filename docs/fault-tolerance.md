# Fault tolerance

Swarm assumes browser workers are unreliable: tabs close, devices sleep, networks drop, and results can be corrupt. The coordinator treats every assignment as a bounded lease, not a permanent ownership grant.

## Liveness

- Participants send `HEARTBEAT` every 2 seconds. The coordinator timestamps each heartbeat in the worker registry.
- The maintenance sweep runs every 250 ms and marks workers disconnected after the configured heartbeat timeout (12 seconds by default, 5 seconds in integration tests).
- Hosts send `PING` every 10 seconds so an idle dashboard does not look dead to the WebSocket read timeout.

## Leases

Each assignment has a random `leaseId` and expiry. The coordinator stores:

- task state (`LEASED` or `RUNNING`)
- owning worker ID
- lease ID and expiry
- attempt count and reassignment count
- in-flight lease map on the worker

Every `TASK_STARTED`, `TASK_PROGRESS`, and `TASK_RESULT` is checked against task ID, job ID, lease ID, worker ID, and current attempt. Stale messages are rejected; they cannot complete a task owned by a newer attempt.

## Recovery paths

### Worker disconnect

`HandleClose` calls `disconnectWorkerLocked`, which:

1. Invalidates all leases held by the worker.
2. Forces each affected task back to `QUEUED`.
3. Clears worker, lease, assignment, and start timestamps.
4. Increments attempt and reassignment counters.
5. Emits `task.reassigned` and `worker.disconnected`.
6. Updates waiting-job state and broadcasts a fresh snapshot.

### Lease expiry

The sweep finds expired leases independently of socket close. If a worker is still connected but stops reporting progress, its lease still expires and the task is requeued. This covers silent failures where the WebSocket stays open.

### Retry limits

Tasks have a maximum attempt count (3 by default). A task that exhausts its attempts is failed rather than retried forever. Retry, recovery, and reassignment counts are recorded in metrics.

### Bad results

A result is rejected when:

- checksum/structure is invalid
- bytes do not match the expected task shape
- sampled verification finds reference mismatches
- the lease is stale or belongs to another worker

Rejected results trigger the same recovery path, so a correct worker can pick up the task again. Corrupt bytes are never stored as accepted results.

## Verification

Verification is mode-dependent:

| Mode | Behaviour |
| --- | --- |
| `structural` | Shape/type checks only |
| `sampled` | Deterministic recomputation of up to 24 sampled units per task; default |
| `full` | Larger bounded recomputation (up to 65,536 units) |

For Monte Carlo, the compact result allows every sample count to be checked. For Mandelbrot, sampled verification recomputes pixels using the Go reference kernel and tolerates a small palette rounding difference. For batch images, sampled verification recomputes exact RGBA bytes from the seeded source and bundled filter; there is no rounding tolerance because both sides use integer kernels.

## What is not guaranteed

- Sampled verification is not a Byzantine-proof correctness guarantee. It detects accidental corruption and obvious cheating with high probability, not every possible adversarial strategy. See [security.md](security.md).
- Without `-state-dir`, a coordinator restart loses sessions, leases, and results.
- With `-state-dir`, sessions, terminal results, metrics, and retained events survive, but active jobs are failed, leases are cleared, and workers must rejoin. There is no resumable durable queue. See [operations.md](operations.md).
- The coordinator is a single point of failure; there is no leader election or multi-coordinator replication.

## Tests

- `internal/tasks/task_test.go` verifies state transitions and expired lease discovery.
- `internal/api/integration_test.go` includes `TestWorkerLossReassignsLeaseAndCompletesJob`: a real WebSocket worker accepts a lease, disconnects, and the surviving worker completes the recovered job. The test asserts reassignment events, task reassign counts, and recovery metrics.
- `internal/coordinator/state_test.go` verifies that a snapshot restores credentials, terminal results, output, and metrics while marking interrupted jobs and tasks failed and clearing their leases.
