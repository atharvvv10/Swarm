# Security

## Trust model

Swarm is designed for localhost and trusted LAN demonstrations. The host creates a session and shares an invitation URL containing a participant token. Anyone with that URL may contribute compute to that session. The host token is separate and never appears in the invitation URL.

An optional shared operator token can be configured to gate privileged REST bootstrap and host reads. It is a bearer secret, not a per-user identity.

This is capability-based access, not user identity. There are no accounts, passwords, or audit logs.

## Credentials

- Room code: human-readable session identifier, generated with `crypto/rand`; not a secret.
- Operator token: optional operator-configured bearer secret. Grants privileged REST bootstrap and host reads when enabled; configured through `SWARM_AUTH_TOKEN` or `-auth-token-file`.
- Host token: 24 random bytes, hex encoded. Grants job submit, cancel, and host WebSocket role.
- Participant token: 24 random bytes, hex encoded. Grants participant WebSocket role and worker registration for that session only.
- Worker instance ID: per-tab identifier. It distinguishes workers but is not an authority credential.

Token comparison uses `crypto/subtle.ConstantTimeCompare` via `Session.ValidHostToken` and `Session.ValidParticipantToken`. Tokens are never logged.

Role separation is enforced server-side on every message. A client cannot declare itself a host after joining as a participant; the coordinator stores the authenticated role on the socket. Repeated `HELLO` or `WORKER_REGISTER` frames cannot change an already authenticated identity. A live worker is owned by exactly one transport connection; task messages and close handling require that ownership, and reconnect transfers it only after the prior connection is disconnected. Ownership validation and the coordinator mutation share one critical section, and outbound task/cancel/liveness lookups use the registry's current `ConnectionID` rather than mutable worker identity. REST host operations require `X-Swarm-Host-Token`, and the participant token is rejected there. When operator auth is enabled, privileged REST endpoints also require `Authorization: Bearer <operator-token>`; both checks must pass. WebSocket role authentication still uses session tokens because the browser WebSocket API cannot set arbitrary headers.

`SESSION_STATE` uses the same sanitized snapshot as the host state endpoint. It omits host and participant tokens, worker credentials, transport connection IDs, and in-flight lease IDs; `TestSnapshotOmitsCredentialsAndConnectionOwnership` checks the serialized payload. The snapshot is still session-wide state intended for a trusted LAN session, not a confidential per-participant view.

## Code execution

- The coordinator never accepts arbitrary JavaScript, WASM, module URLs, or shell commands from clients.
- Only workloads registered in `internal/workloads` can be submitted.
- Workload config is decoded with `DisallowUnknownFields` and range-checked before partitioning.
- Browser computation runs in dedicated Web Workers, not on the host page's main thread.
- Participants must give explicit consent before starting the runtime.
- The participant runtime stops sending work requests when the tab is hidden or the user pauses.
- Batch image sources can be generated from a seed or uploaded by the host as PNG/JPEG. Uploads are decoded and canonicalised server-side; workers receive only their tile plus a one-pixel halo, never the full image. Uploads are refused while state persistence is enabled because task specs and result bytes are otherwise written to the state snapshot.

## Transport and HTTP hardening

- WebSocket messages must be text frames; binary control frames are rejected.
- Envelopes are size-limited, version-checked, and type-checked before payload decoding.
- Unknown payload fields are rejected.
- Per-client inbound rate limiting (120 messages/second by default) applies backpressure: excess frames wait for a token instead of being silently dropped, preserving leases and result messages under bursts.
- Bounded outbound queues and write deadlines; slow clients are disconnected instead of blocking coordinator state.
- HTTP headers include `X-Content-Type-Options`, `Referrer-Policy`, `X-Frame-Options`, and a restrictive Content-Security-Policy.
- Optional built-in TLS requires a certificate and key pair, uses TLS 1.2 or newer, and enables HSTS; invitation URLs become `https://` and sockets use `wss:`.
- Static file serving resolves paths under the compiled frontend directory and rejects traversal attempts.
- Body decoders are size-limited to 1 MiB.

## Result integrity

- Every result carries an FNV-1a 64 checksum. This detects transport corruption, not malicious recomputation.
- Sampled verification independently recomputes deterministic reference values on the coordinator.
- Accepted bytes are stored only after structural and verification checks pass.
- Worker-reported `computeMs` is metadata; measured reports use coordinator clocks.

## Operational boundaries

- `-lan` binds to all interfaces and advertises a LAN URL. Use it only on trusted networks; TLS does not replace network policy or authentication.
- TLS is opt-in and terminates at the coordinator. The operator supplies and protects the private key; there is no certificate provisioning or renewal.
- Session creation is guarded by the optional operator bearer token only; there is no session yet, so there is no host token to send. Session-scoped host endpoints (state, job submit, results, reports, cancel, event replay) require `X-Swarm-Host-Token`. When operator auth is enabled, those session-scoped endpoints also require the operator bearer token; both checks must pass.
- `/api/health`, `/api/config`, static assets, and the WebSocket upgrade remain public. `/api/config` reports `authRequired` so the host UI can show a login screen; it never returns the operator token.
- Participants still need the participant token only for WebSocket join/register flows. Do not expose the service publicly without TLS, network policy, and a stronger identity layer if needed.
- With `-state-dir`, sessions and credentials survive a restart because snapshots include bearer tokens. Protect the state directory and its backups like a secret store. The operator token is not written to state snapshots.
- Without `-state-dir`, sessions and credentials remain in-memory only and a restart invalidates them.
- Turnstile-style bot detection, per-IP rate limiting, user accounts, and audit-grade access logs are out of scope.

## Residual risk

Sampled verification is probabilistic against a determined adversary. A participant could return a tile that matches sampled pixels but differs elsewhere. Increasing verification to `full` reduces this risk at the cost of coordinator CPU. Strong guarantees would require redundant assignment, committee consensus, or cryptographic proofs, none of which are implemented here.

The npm dependency tree reports 0 vulnerabilities, and all install scripts are reviewed by `scripts/verify.ps1`. See [validation.md](validation.md) for the observed results.
