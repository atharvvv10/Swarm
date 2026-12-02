# Scheduling

Schedulers are interchangeable policies behind a small interface:

```go
type Scheduler interface {
    Name() string
    Pick(s Snapshot, workerID string) (string, bool)
    OnJobStart(jobID string, taskIDs []string, workerIDs []string)
    OnJobEnd(jobID string)
    OnTaskReleased(jobID, taskID, fromWorkerID string)
}
```

The coordinator builds an immutable `Snapshot` containing queued tasks and ready workers, then calls `Pick` while holding the coordinator mutex. The chosen task is leased atomically. Policies never mutate stores or send messages.

## Worker eligibility

A worker is eligible when it is `READY`, has at least one free slot, and advertises the task's kernel. Tasks with an empty kernel are treated as universally compatible. Workers can advertise 1–16 local Web Worker slots and a resource profile that caps the runtime's concurrency.

## Policies

| Name | Behaviour | Best for |
| --- | --- | --- |
| `pull` | First compatible queued task in creation order | Predictability, low overhead, default |
| `static` | Partitions task IDs across the workers present at job start | Stable ownership, repeatable experiments |
| `roundrobin` | Rotates assignment across eligible workers | Even distribution across similar devices |
| `adaptive` | Gives larger tasks to workers with higher measured throughput | Throughput-aware ordering; unverified advantage on equal-device clusters |

`adaptive` uses the registry's EWMA of observed work units per second, updated from accepted task results, plus RTT and free slot information. It never reads browser-reported compute time as authoritative throughput. It does not repartition tasks or measure network topology; with equal-sized tasks and similar workers there is no measured advantage over `pull`, `static`, or `roundrobin` in the local benchmark.

## Assignment lifecycle

1. Worker sends `REQUEST_TASK` with its worker ID and capacity.
2. Coordinator verifies the worker ID belongs to that socket.
3. Snapshot is built from queued tasks and ready workers.
4. Policy picks one task ID.
5. Coordinator transitions it to `LEASED`, stores lease ID/expiry, increments slot usage, and sends `TASK_ASSIGN`.
6. Lease duration is the configured base plus a bounded size-dependent extension, capped at 90 seconds.

Assignment is event-driven and capacity-aware: workers request work when slots free or on a low-frequency fallback (no 180 ms hot poll). The coordinator assigns one task per request and performs fair idle sweeps that prefer workers with free capacity, lower in-flight load, and fewer completed tasks, giving ready workers a fair chance without draining the queue into one fast socket.

## Single-worker mode

When `mode` is `single`, the coordinator selects the earliest-registered ready worker that supports every kernel required by the job. If no compatible worker is ready at submission, the job waits and pins the first compatible worker it successfully queues an assignment for. If the pinned worker disconnects or pauses, the job waits for that worker. This keeps single-worker runs comparable as a browser baseline.

## Kernel compatibility

A pick is rejected if the worker does not advertise the task's kernel. This lets future workloads introduce new kernels without breaking existing participants: unsupported workers simply receive no tasks for those jobs.

## Fairness and backpressure

- One assignment per request prevents a fast socket from monopolising the queue.
- Bounded outbound queues prevent slow sockets from blocking state transitions.
- Inbound rate limiting applies backpressure instead of dropping frames, so a burst of small-task messages cannot lose a `TASK_RESULT` or `REQUEST_TASK` and strand a slot behind an expired lease.
- Paused workers are excluded from snapshots.
- A worker with no free slots receives no assignment; no placeholder task is fabricated.

## Adding a policy

1. Implement `Scheduler` in `internal/scheduler`.
2. Register it in `NewRegistry`.
3. It automatically appears in `/api/state` `schedulers` and the Workloads UI selector.

No coordinator changes are required unless the policy needs new snapshot fields. Add those fields explicitly rather than reaching into stores.
