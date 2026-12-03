# Wire protocol

Protocol version: **1**. Transport: WebSocket text frames with subprotocol `swarm.v1`. All payloads are JSON.

## Envelope

```json
{
  "v": 1,
  "type": "TASK_ASSIGN",
  "id": "correlation-id",
  "session": "optional-session-id",
  "payload": {}
}
```

`protocol.Decode` validates version, message type, envelope lengths, and payload size before any payload is interpreted. Payload decoding uses `DisallowUnknownFields`, so protocol drift is rejected rather than silently ignored.

Message types: `HELLO`, `JOIN_ACCEPTED`, `JOIN_REJECTED`, `WORKER_REGISTER`, `CAPABILITIES`, `BENCHMARK_RESULT`, `WORKER_READY`, `WORKER_PAUSE`, `WORKER_RESUME`, `HEARTBEAT`, `REQUEST_TASK`, `TASK_ASSIGN`, `TASK_STARTED`, `TASK_PROGRESS`, `TASK_RESULT`, `TASK_FAILED`, `TASK_CANCEL`, `TASK_ACK`, `JOB_SUBMIT`, `JOB_CANCEL`, `SESSION_STATE`, `CLUSTER_EVENT`, `ERROR`, `PING`, `PONG`.

## Authentication handshake

### Host

1. Client sends `HELLO` with `role: "host"`, `sessionId`, `token`, `client`.
2. Server authenticates the host token and replies `JOIN_ACCEPTED` with `sessionId` and `role`.
3. Host receives `SESSION_STATE` and `CLUSTER_EVENT` broadcasts. It sends `PING` every 10 seconds as a keepalive. These dashboard broadcasts go only to host sockets. Participants receive their own job and connection messages.

### Participant

1. Client sends `HELLO` with `role: "participant"`, `code`, `token`, `label`, `client`.
2. Server authenticates the participant token and replies `JOIN_ACCEPTED` with `sessionId`, `role`, and `workerCredential`. There is deliberately no `workerId` yet.
3. Client sends `WORKER_REGISTER` with `label`, `credential`, `instanceId`, and `capabilities`.
4. Server allocates or restores the worker and replies `JOIN_ACCEPTED` with `workerId`.
5. Client sends `CAPABILITIES`, `BENCHMARK_RESULT`, and `WORKER_READY`.

`instanceId` distinguishes browser tabs that share one invitation URL. It is not a credential; the participant token authorises participation.

## Worker protocol

- `CAPABILITIES`: `logicalConcurrency`, `kernels`, `wasm`, `resourceProfile`, `maxWorkers`.
- `BENCHMARK_RESULT`: `kernel`, `durationMs`, `operations`, `throughput`.
- `WORKER_READY`: `{ "ready": true }`.
- `WORKER_PAUSE`: `paused`, `policy` (`finish` or `cancel`).
- `WORKER_RESUME`: `{}`.
- `HEARTBEAT`: `timestamp`, `rttMs`, `inFlight`, `completed`, `queueDepth`; answered with `PONG`.
- `REQUEST_TASK`: `workerId`, `capacity`, `completed`.

Registered kernel IDs are `mandelbrot.v1`, `montecarlo.v1`, `image.filter.v1`, and `image.filter.v2`. `image.filter.v1` carries deterministic generated sources; `image.filter.v2` carries host-uploaded source tiles. Schedulers match a task's kernel against the capabilities a worker advertised at registration.

## Task protocol

`TASK_ASSIGN` carries `taskId`, `jobId`, `leaseId`, `workloadId`, `version`, `kind`, `attempt`, `params`, `expiresAt`, and `leaseMs`.

The worker replies:

```text
TASK_STARTED  { taskId, jobId, leaseId }
TASK_PROGRESS { taskId, jobId, leaseId, progress }   // optional
TASK_RESULT   { taskId, jobId, leaseId, data, checksum, computeMs, bytes }
```

- `data` is standard base64 of the raw workload result.
- `checksum` is a decimal FNV-1a 64-bit value. It is an integrity check, not correctness proof.
- `computeMs` and `bytes` are worker-reported metadata; coordinator timings are recorded separately.

The coordinator answers with `TASK_ACK` (`accepted`, optional `reason`). `TASK_CANCEL` may be sent when a lease is lost or the job is cancelled. `TASK_FAILED` carries `taskId`, `leaseId`, `reason`.

## Job protocol

`JOB_SUBMIT` and REST `POST /api/sessions/{code}/jobs` accept:

```json
{
  "workloadId": "mandelbrot",
  "config": { "width": 256, "height": 256, "maxIter": 128, "zoom": 1, "centerX": -0.5, "centerY": 0, "tileSize": 64, "palette": "viridis" },
  "scheduler": "roundrobin",
  "mode": "distributed",
  "verification": "sampled",
  "label": "optional"
}
```

Batch image jobs use `"workloadId": "batch-image"` with config `{ "width": 256, "height": 256, "tileSize": 64, "seed": 2026, "source": "checker", "filter": "blur" }`. An uploaded source uses `"source": "upload"` with `"inputHash": "<sha256>"`; the source is first uploaded with `POST /api/sessions/{code}/image`, which returns `{ "inputHash", "width", "height", "bytes" }`. Uploads are accepted only as PNG or JPEG and only when state persistence is disabled.

`JOB_CANCEL` carries `jobId`. REST cancel is `POST /api/jobs/{jobId}/cancel` with the `X-Swarm-Host-Token` header.

## REST surface

| Method | Path | Auth | Purpose |
| --- | --- | --- | --- |
| GET | `/api/health` | none | Liveness, version, protocol |
| GET | `/api/config` | none | Runtime configuration, including `tls`, `statePersistence`, and `authRequired` |
| GET | `/api/auth/check` | operator token when configured | Validate an operator bearer token |
| POST | `/api/sessions` | operator token when configured | Create session and credentials |
| GET | `/api/sessions/{code}` | host token | Session metadata |
| GET | `/api/sessions/{code}/state` | host token | Authoritative snapshot for the UI |
| POST | `/api/sessions/{code}/image` | host token | Upload and canonicalise one PNG or JPEG source image | 
| POST | `/api/sessions/{code}/jobs` | host token | Submit job |
| GET | `/api/jobs/{id}` | host token | Job metadata and counts |
| GET | `/api/jobs/{id}/results` | host token | Accepted result bytes and metadata |
| GET | `/api/jobs/{id}/report` | host token | JSON benchmark report |
| GET | `/api/jobs/{id}/report?format=csv` | host token | CSV benchmark report |
| POST | `/api/jobs/{id}/cancel` | host token | Cancel job |
| GET | `/api/events?since=N&limit=N` | host token | Event feed |
| GET | `/ws` | token in `HELLO` | WebSocket upgrade |

When an operator token is configured, every `/api/...` route except `/api/health` and `/api/config` also requires `Authorization: Bearer <operator-token>`. "host token" means the `X-Swarm-Host-Token` header. Both checks must pass where both apply. Static assets and `/ws` stay public; WebSocket role authentication remains inside `HELLO` because browsers cannot set arbitrary WebSocket headers.

`limit` on `/api/events` defaults to 200 and is capped at 1000; event sequence numbers continue across state restores.

See [security.md](security.md) before exposing the service beyond localhost or a trusted LAN.
