# Swarm

**One render. Two browsers. Close one and watch the other finish.**

Swarm turns laptops and phones into a small compute cluster. A Go coordinator breaks a job into tasks, gives them to devices that opt in, and assembles the verified results.

[Watch the handoff](#watch-a-worker-drop) · [Try it locally](#quick-start) · [See the Wi-Fi results](#tested-on-a-laptop-and-a-phone)

## Watch a worker drop

![Live Swarm capture. Two browsers begin rendering a fractal. Worker A disconnects, Worker B finishes the reassigned tiles, and the render completes.](docs/media/swarm-recovery.gif)

In this run, Worker A disconnects mid-render. Swarm requeues its **two unfinished tiles**, Worker B finishes them, and all **96 tiles** complete with zero sampled verification mismatches. Dashed amber borders mark the reassigned tiles.

## Quick start

**You’ll need** Go 1.24+ and Node.js 22.12+.

```powershell
git clone https://github.com/atharvvv10/Swarm.git
cd Swarm
go build -o swarm.exe ./cmd/swarm
cd web
npm ci
npm run build
cd ..
.\swarm.exe -addr 127.0.0.1:8080 -static web/dist
```

1. Open <http://127.0.0.1:8080> and select **Create session**.
2. Open the invite in two browser windows, select **Approve and join** in each one, and keep both worker pages visible.
3. Select **Run demo** on the host. Close one worker window while it has tiles in progress, then look for **Tile recovery** on the Jobs page.

For a phone on the same trusted Wi-Fi, start the coordinator with `-lan` and use **Copy invite** or **Show phone QR code**. [Full demo walkthrough](docs/demos.md#quick-recovery-demo) · [LAN setup and operator sign-in](docs/operations.md)

![Swarm host dashboard with session setup, a fractal preview, and three workload cards.](docs/media/swarm-dashboard.png)

## Run your own comparison

With two devices ready, choose **Benchmarks → Run comparison**. Swarm runs the same fractal first on one device and then across devices. The results show both wall-clock times, each device’s tile count, and any reconnects, recovered tasks, or sampled verification mismatches.

![Guided benchmark from a real run showing one browser worker versus two browser workers on the same computer, with elapsed time and tile counts.](docs/media/swarm-benchmark.png)

This capture uses two browser workers on one machine. For a laptop-and-phone comparison, join from both devices and keep the same workload settings. [Benchmark methodology](docs/benchmarks.md)

## Tested on a laptop and a phone

Large renders exposed a problem as job history grew: worker browsers were receiving dashboard updates, including finished images. Swarm now sends that history only to hosts.

| Measured check | Before | After |
| --- | ---: | ---: |
| Worker WebSocket payload across 10 local renders | 802.92 MB | 0.33 MB |
| Median large-render time with a laptop and phone over Wi-Fi | 3.80 s | 1.90 s |
| Large Wi-Fi runs requiring task recovery | 5 of 5 | 0 of 10 |

In the Wi-Fi retest, **both devices contributed to all ten renders**. The phone completed **237 of 480 tiles** with zero reconnects. The traffic figures come from a separate same-computer test. The Wi-Fi figures describe the sessions measured on this laptop and phone. [Raw Wi-Fi results](web/bench/results/phone-reconnect-2026-12-03.json) · [Worker traffic results](web/bench/results/worker-traffic-2026-12-02.json)

## What you can run

| Workload | What each worker does |
| --- | --- |
| Mandelbrot | Computes a tile of the fractal image. |
| Monte Carlo | Samples a share of the points used to estimate π. |
| Batch image filters | Applies a filter to a tile from a generated image or a PNG/JPEG you upload. |

## How it works

```mermaid
flowchart LR
    H["Host dashboard"] -->|Submit job| C["Go coordinator"]
    C -->|Lease tasks| B["Browsers running Web Workers"]
    B -->|Return results| C
    C -->|Dashboard updates and accepted results| H
    C -->|Requeue work on worker loss| C
```

The coordinator owns job and lease state. Scheduling policies choose which tasks to assign, and each browser runs bundled kernels in Web Workers after the user approves. Results are checked against the coordinator’s verification rules before the host assembles the output. [Architecture](docs/architecture.md) · [Wire protocol](docs/protocol.md) · [Fault recovery](docs/fault-tolerance.md)

## Development and verification

From the repository root in PowerShell, build the app as shown above and install the browser runtimes:

```powershell
cd web
npx playwright install chromium firefox webkit
cd ..
go test ./...
.\scripts\verify.ps1
```

| Command | What it checks |
| --- | --- |
| `.\scripts\verify.ps1` | Go and frontend tests, race detection, browser checks, and build |
| `.\scripts\verify-recovery.ps1` | Worker loss across all four schedulers |
| `.\scripts\verify-full.ps1` | Full result verification across all four schedulers |
| `.\scripts\benchmark.ps1` | Repeated Chromium worker measurements |

Coordinator code lives in `cmd/swarm` and `internal/`. The React host UI and Web Worker runtime live in `web/src`. Browser tests are in `web/e2e` and `web/e2e-auth`.

Swarm is designed for local use and trusted LAN demos. See the [security model](docs/security.md), [operations guide](docs/operations.md), and [known limitations](docs/limitations.md) for deployment details.

[MIT License](LICENSE)
