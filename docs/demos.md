# Demo script

This script demonstrates real distributed execution with two or more browser workers.

## Quick recovery demo

1. Start Swarm and create a session in **Overview**.
2. Join from two browsers. For a phone on the same Wi-Fi, start the coordinator in LAN mode and use **Show phone QR code** on the host.
3. When both devices are ready, click **Run demo**. The Jobs page shows queued tiles, tiles currently assigned to each device, and accepted image pixels as they arrive.
4. Close one participant window while it has tiles in progress. Reassigned tiles get dashed amber borders. **Tile recovery** shows which device released the work and which one picked it up or finished it.

The preset uses a 1536 × 1024 Mandelbrot image with 128 px tiles, round-robin scheduling, and sampled verification. If the job finishes before you can drop a worker, set up the two windows side by side and run it again.

For a two-device timing comparison, use the same settings in **Workloads** for a small and a large job. Run each size with only the laptop connected, then repeat with the laptop and phone connected. Confirm that both devices contributed in the shared runs. Keep the scheduler and verification mode fixed, record one warm-up and at least five measured runs per setup, and compare the median wall-clock times in the job reports.

## 1. Start the coordinator

```powershell
$env:Path = [System.Environment]::GetEnvironmentVariable('Path','Machine') + ';' + [System.Environment]::GetEnvironmentVariable('Path','User')
go build -o swarm.exe ./cmd/swarm
cd web
npm run build
cd ..
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist -verification sampled
```

Keep the server terminal open. Open <http://127.0.0.1:8080> in the host browser. For an HTTPS/WSS demo, add `-tls-cert cert.pem -tls-key key.pem` and use the `https://` address; see [operations.md](operations.md). If the coordinator was started with `SWARM_AUTH_TOKEN` or `-auth-token-file`, the host browser first shows an operator login screen; enter that token before continuing.

## 2. Create a session

1. Click **Create session**.
2. Note the room code and host status.
3. Copy the invitation URL.

The host token stays in the host browser's local storage; the invitation URL contains only the participant token.

## 3. Add participants

Open the invitation URL in at least two separate browser tabs, windows, or browser profiles.

For each participant:

1. Enter a device label such as `Laptop` or `Phone`.
2. Select a resource profile (`low`, `balanced`, or `high`).
3. Read the consent notice.
4. Check the consent box and click **Approve and join**.

Each tab receives its own worker identity. The host **Cluster** page should show both workers as READY.

## 4. Launch a distributed workload

1. On the host, open **Workloads**.
2. Select `mandelbrot`.
3. Use 256 × 256 image, 64 px tiles, 128 iterations, `viridis`.
4. Choose `roundrobin` (or `adaptive` for a heterogeneous demo).
5. Keep mode `distributed` and verification `sampled`.
6. Click **Launch workload**.

The UI moves to **Jobs**. As tiles are accepted, the progressive reconstruction fills in. Use **Color tiles by device** to see which worker computed each finished tile.

## 5. Show that work was really distributed

Use the **Event Log** or REST:

```powershell
$code = '<room code>'
$hostToken = '<host token from the host UI>'
$headers = @{ 'X-Swarm-Host-Token' = $hostToken }
# If operator auth is enabled, also add: $headers.Authorization = "Bearer <operator token>"
Invoke-RestMethod -Headers $headers "http://127.0.0.1:8080/api/sessions/$code/state" |
  Select-Object -ExpandProperty events | Where-Object { $_.type -eq 'task.assigned' }
```

Different `workerId` values should appear for different task IDs. The **Jobs** page also shows per-worker contributions and coordinator-side timings.

## 6. Demonstrate recovery

While a job is running:

1. Close one participant tab, or click **Pause** and choose a cancel policy if available.
2. The coordinator marks the worker disconnected, invalidates its leases, and requeues its tasks.
3. The remaining worker picks up the recovered tasks.
4. The **Event Log** shows `worker.disconnected` and `task.reassigned`.
5. The job still completes.

See [fault-tolerance.md](fault-tolerance.md) for the exact recovery sequence.

## 7. Demonstrate verification

Submit a job with `--verification full` by restarting the coordinator with `-verification full`, or choose `full` through the API. The report shows more verified units and coordinator-side verification time.

To show rejection, a participant would need to return mismatched bytes; the built-in browser runtime always computes the bundled kernel correctly. The Go workload unit tests directly corrupt a tile and assert that sampled verification detects it.

## 8. Monte Carlo alternative

1. Open **Workloads** and select `montecarlo`.
2. Use 10,000 samples, 2,500 samples per task, seed 42.
3. Launch with any scheduler.
4. Open **Jobs** to see the π estimate and accepted-task count.

Because the workload is seeded and aggregated from canonical task specs, completion order does not change the final estimate.

## 9. Batch image alternative

1. Open **Workloads** and select **Batch image filters**.
2. Use 128 × 128 px, 64 px tiles, seed 7, source `checker`, and filter `blur` (or `invert` for a fast contrast demo).
3. Choose `roundrobin` and keep verification `sampled`.
4. Click **Launch workload**.
5. On **Jobs**, watch the reconstructed output fill in tile by tile and check the per-worker contribution panel.

The source image is regenerated from the seed on every device, so no upload is required. Neighbourhood filters read one pixel beyond each tile from that generated source; the coordinator verifies sampled output pixels against its own Go reference kernel.

## 10. Benchmarks and reports

```powershell
# while the server is running
cd web
npm run bench
cd ..
```

Results are written to `web/bench/results`. Individual job reports are available at the following paths. They require `X-Swarm-Host-Token`, plus `Authorization: Bearer <operator token>` when operator auth is enabled:

- `/api/jobs/{jobId}/report` (JSON)
- `/api/jobs/{jobId}/report?format=csv` (CSV)
- `/api/jobs/{jobId}/results` (accepted bytes and metadata)
