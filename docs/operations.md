# Operations

## Default deployment

The binary binds to `127.0.0.1:8080` and serves the compiled frontend and REST/WebSocket API from one process. `-addr` changes the bind address. `-lan` binds to `0.0.0.0` and advertises the first non-loopback IPv4 address; use it only on a trusted network.

`/api/config` reports the running version, protocol version, bind address, LAN URL, network mode, `tls`, `statePersistence`, and `authRequired` flags. It never returns credentials.

## TLS

TLS is optional and built in. Supply both flags together:

```powershell
.\swarm.exe -addr 127.0.0.1:8443 -static web/dist `
  -tls-cert 'C:\path\to\cert.pem' -tls-key 'C:\path\to\key.pem'
```

- The server uses `crypto/tls` with TLS 1.2 as the minimum version and calls `ListenAndServeTLS`.
- Session invitation URLs switch from `http://` to `https://`; the frontend already switches WebSockets from `ws:` to `wss:` based on the page protocol.
- Responses include `Strict-Transport-Security: max-age=31536000` when TLS is enabled.
- A mismatched `-tls-cert`/`-tls-key` pair is rejected at startup with exit code 2.
- The binary does not obtain, renew, or trust certificates. Self-signed certificates need to be trusted by participant browsers; a reverse proxy remains a valid alternative.

A real HTTPS run was validated with a locally generated self-signed certificate and `curl -k`; see [validation.md](validation.md).

## Operator authentication (opt-in)

By default the prototype keeps its original unauthenticated bootstrap behaviour. Set a shared operator token to require `Authorization: Bearer <token>` on privileged REST endpoints:

```powershell
$env:SWARM_AUTH_TOKEN = 'a-long-random-secret-value'
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist

# or, preferably for secret managers:
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist -auth-token-file 'C:\path\to\operator-token.txt'
```

- `-auth-token` is also accepted, but a command-line value can appear in process listings; prefer the environment variable or a protected token file.
- `-auth-token` and `-auth-token-file` are mutually exclusive; an explicit flag takes precedence over the environment variable.
- The token is trimmed of surrounding whitespace, never logged, and never written to state snapshots. A short token produces a startup warning but is not rejected.
- `/api/health` and `/api/config` stay public for readiness and UI discovery. `/api/config` reports `authRequired`.
- `GET /api/auth/check` validates a bearer token without creating a session. The host UI uses it for the login screen.
- All other `/api/...` routes require both the operator token and the session-scoped `X-Swarm-Host-Token` where applicable.
- Static assets and `/ws` remain public; WebSocket joins still authenticate the host or participant token inside `HELLO`.
- The operator token is stored in the host browser tab's `sessionStorage`, not `localStorage`, and can be cleared from that browser in Settings. Clearing the browser value does not change the server-side token.

This is one shared bearer secret, not user identity or an audit trail. Combine it with TLS and network policy before exposing the service beyond a trusted environment.

## Durable state and restart recovery

Persistence is optional:

```powershell
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist -state-dir 'C:\swarm-state'
```

- State is written atomically to `state.json` in the directory every 5 seconds and again on normal shutdown.
- The file is created with owner-only permissions when the platform honours POSIX modes.
- The snapshot is versioned. An unknown version or malformed/trailing JSON prevents startup instead of silently losing state.
- Snapshots contain session bearer tokens, accepted result bytes, job specs, tasks, metrics, and retained events. Treat the directory as a credential store and restrict filesystem access and backups accordingly.
- Public REST responses still omit credentials and private result bytes.

On restore:

- Sessions, credentials, terminal jobs, accepted results, job output, metrics, and retained events are restored.
- Jobs that were `SUBMITTED`, `RUNNING`, or `WAITING_FOR_WORKERS` are marked `FAILED` with reason `interrupted by coordinator restart`. Their non-terminal tasks are marked `FAILED` and leases are cleared.
- Metrics for interrupted jobs are finalized using the restart time.
- Worker sockets cannot survive a restart; participants must rejoin. Scheduler-internal assignment maps are not durable, so interrupted jobs are not resumed.
- A `coordinator.restored` event is appended and event sequencing resumes above the persisted sequence.

State snapshots are a single-coordinator restart aid, not a replicated journal, database, or audit-grade event store.

## Event replay

`GET /api/events?since=N&limit=N` returns retained events after sequence `N` in ascending order. The default limit is 200 and the maximum is 1000. Sequence numbers continue across restores. Clients that miss live WebSocket events can resynchronise from the last sequence they observed.

## Resource notes

- Snapshot size is bounded to 256 MiB on load. Jobs are limited to 2048 tasks, so normal workloads stay far below that.
- Snapshot writes use a temporary file followed by rename, so a crash during a write leaves the previous `state.json` intact.
- No external database, cloud service, Docker image, or network dependency is required.
