# Physical multi-device runbook

This runbook is for the validation that cannot be performed from this workspace: separate physical devices on a trusted LAN or over a VPN/WAN. **No physical-device results are recorded here.** Execute the steps and fill the evidence table with observed values only.

## Scope

The automated suite already covers real Chromium, Firefox, WebKit, and mobile-profile browser workers on one machine, plus a same-machine LAN-address bind/advertise check. Those runs do not prove behaviour across devices, operating systems, radios, heterogeneous CPUs, or real network loss/latency.

Use this runbook for:

- two or more real devices, each in a separate browser;
- `pull`, `static`, `roundrobin`, and `adaptive` under full verification;
- single-device mode with several participants present;
- worker loss and pause/resume in the middle of a job;
- optionally, TLS termination with a certificate trusted by every device.

Do not expose the coordinator to the public internet for this prototype runbook. Use a trusted LAN or a private VPN.

## 1. Build and prepare

On the coordinator machine:

```powershell
# from the extracted handoff bundle / repository root
go build -o swarm.exe ./cmd/swarm
cd web
npm ci
npm run build
cd ..
```

Record the exact commit/archive identifier (or the handoff bundle name), `go version`, `node --version`, and the compiled binary hash. Do not use a stale `web/dist`.

## 2. Start the coordinator

Set an operator token if the host API will be reachable from other machines. Prefer a protected file over a command-line secret:

```powershell
$env:SWARM_AUTH_TOKEN = 'replace-with-a-long-random-secret'
# from the extracted handoff bundle / repository root
.\swarm.exe -addr 0.0.0.0:8080 -lan -static web/dist `
  -verification full -state-dir '.\swarm-state-physical'
```

For TLS, add `-tls-cert <cert.pem> -tls-key <key.pem>` and use the HTTPS URL below. The certificate must be trusted by every participant device; a self-signed certificate requires explicit trust or a private CA. A public-CA/reverse-proxy deployment is a separate, unvalidated scenario.

Confirm readiness and discovery:

```powershell
Invoke-RestMethod 'http://<coordinator-ip>:8080/api/health'
$config = Invoke-RestMethod 'http://<coordinator-ip>:8080/api/config'
$config | Format-List networkMode,lanURL,tls,authRequired,version,protocol
```

Expected observed fields: `networkMode=lan`, the reachable LAN/VPN URL, and `authRequired` matching your token choice. Do not paste tokens into notes or screenshots.

## 3. Create a session

```powershell
$operator = @{ Authorization = 'Bearer <operator-token>' } # omit when auth is disabled
$created = Invoke-RestMethod -Method Post `
  -Uri 'http://<coordinator-ip>:8080/api/sessions' `
  -Headers $operator -ContentType 'application/json' `
  -Body '{"label":"physical-device-trial"}'

$created | Select-Object code,hostToken,participantToken,inviteURL
```

Keep `hostToken` and `participantToken` secret and out of captured artifacts. Use `$created.code` for REST paths and `$created.inviteURL` for participants. If the invite advertises an unreachable address, fix routing/firewall rules before recording any measurements.

## 4. Join real devices

On each physical device:

1. Open the invite URL in a current supported browser.
2. Record device model, OS version, browser/engine version, network type (Ethernet/Wi-Fi/cellular), and whether the tab is foregrounded.
3. Grant explicit consent and choose a resource profile.
4. Wait for `READY` in the host Cluster view.
5. Record the generated worker ID, advertised kernels, `logicalConcurrency` (an estimate), worker slots, and measured calibration.

Verify that every intended device has a distinct worker ID. Two tabs using the same participant token on one device still get distinct instance IDs; separate devices must also be distinct.

## 5. Run one job per scheduler

Use the host UI, or submit through REST with the host token. A full-verification Mandelbrot job suitable for a first trial:

```powershell
$hostHeaders = @{ 'X-Swarm-Host-Token' = $created.hostToken }
if ($operator) { $hostHeaders['Authorization'] = $operator.Authorization }

$body = @{
  workloadId = 'mandelbrot'
  mode = 'distributed'
  scheduler = 'roundrobin'
  verification = 'full'
  label = 'physical-roundrobin'
  config = @{
    width = 512; height = 512; tileSize = 128; maxIter = 128
    zoom = 1; centerX = -0.5; centerY = 0; palette = 'viridis'
  }
} | ConvertTo-Json -Depth 6

$job = Invoke-RestMethod -Method Post `
  -Uri "http://<coordinator-ip>:8080/api/sessions/$($created.code)/jobs" `
  -Headers $hostHeaders -ContentType 'application/json' -Body $body
$job.id
```

Poll until terminal:

```powershell
do {
  Start-Sleep -Seconds 1
  $status = Invoke-RestMethod `
    -Uri "http://<coordinator-ip>:8080/api/jobs/$($job.id)" -Headers $hostHeaders
} while ($status.job.state -notin @('COMPLETED','FAILED','CANCELLED'))

$status.job | Select-Object id,scheduler,state,totalTasks,verificationMode
$status.counts
```

Save the coordinator CSV/JSON report for each job:

```powershell
Invoke-WebRequest `
  -Uri "http://<coordinator-ip>:8080/api/jobs/$($job.id)/report?format=csv" `
  -Headers $hostHeaders -OutFile "physical-$($job.scheduler).csv"
```

Repeat with `scheduler` set to `pull`, `static`, `roundrobin`, and `adaptive`. Use the same workload config, browser versions, resource profiles, and device set for each comparison. Record wall clock, contributing workers, tasks, verified units, mismatches, retries, and recoveries from the report. Do not infer speedup without identical configurations, and state the one-worker baseline used for any ratio.

## 6. Targeted scenarios

- **Single-device mode with multiple participants present:** all devices join and are READY, submit `mode=single`; assert only `singleWorkerId` receives work and all tasks complete. Repeat with `scheduler=static`.
- **Static worker loss:** with `scheduler=static`, close a participant tab or disable its network while a task is `RUNNING`; assert recovery, no stranded queued tasks, and job completion. Repeat for all four schedulers.
- **Pause/resume:** pause a live worker with policy `finish` and then `cancel`; confirm reserved tasks remain recoverable, in-flight leases follow the selected policy, and the worker can resume and contribute again.
- **Kernel heterogeneity:** if devices advertise different kernel sets, confirm incompatible tasks are never assigned and compatible workers can recover them.
- **TLS:** if enabled, confirm every device loaded the HTTPS invite without certificate warnings and all sockets used `wss://`.

## 7. Evidence template

| Field | Value |
| --- | --- |
| Run date/time and timezone | _fill_ |
| Handoff/binary identifier and hash | _fill_ |
| Coordinator bind/advertised URL | _fill_ |
| `networkMode`, `tls`, `authRequired` | _fill_ |
| Device/browser table (model, OS, browser, network, worker ID) | _fill_ |
| Workload config and verification mode | _fill_ |
| Scheduler | Wall clock | Tasks | Active workers | Units verified | Mismatches | Recoveries | Report file |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `pull` | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ |
| `static` | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ |
| `roundrobin` | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ |
| `adaptive` | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ | _fill_ |
| Failures, timeouts, or manual interventions | _fill_ |

Keep the completed template and raw reports together. If a run fails, preserve the coordinator log and event timeline with tokens redacted; do not replace failed observations with estimates.
