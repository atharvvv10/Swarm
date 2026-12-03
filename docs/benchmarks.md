# Benchmarks

## Guided comparison

Join with at least two ready browser workers in one session, then choose **Benchmarks → Run comparison**. Keep the worker tabs visible. Swarm runs the same 768 × 512 Mandelbrot job in single-device and shared modes using round-robin scheduling and sampled verification. Both jobs appear in **Jobs**, and the guided result shows wall-clock times, per-device tile counts, reconnects, recoveries, and mismatches. Each click runs one pair. Use repeated trials for performance claims.

## Method

Benchmarks are produced by `scripts/benchmark.ps1` / `web/bench/distributed.mjs`, which:

1. Builds/uses a real coordinator on `127.0.0.1:8080` with the configured verification mode (`sampled` by default, `full` when requested).
2. Launches real headless Chromium browser contexts through Playwright. A "worker count" below means browser contexts/participant identities, not physical devices. Each context may contain several Web Worker compute slots (bounded by `maxWorkers` and `navigator.hardwareConcurrency`), so these numbers are neither device counts nor CPU-core counts.
3. For each configured worker count and workload variant, creates a session, joins real participants, waits for READY, submits one job, and waits for coordinator-reported completion.
4. Supports warmups and repeated measured runs via `SWARM_WARMUPS` and `SWARM_REPS`. Reported CSV/JSON values include median/min/max and CV across measured reps; warmups are excluded. CV is the sample standard deviation divided by the median (reported as a ratio, not a percentage); with one rep it is `0.0000` by definition and must not be read as zero variability.
5. Optionally closes one or more worker contexts after task assignment (`SWARM_FAULT_CLOSE_WORKERS`) and requires the job to complete through coordinator recovery.
6. Reads coordinator metrics only; no workers, timings, task counts, results, or speedups are simulated.

The runner rejects jobs with verification mismatches or fewer contributing workers than requested. A job that does not finish within `SWARM_JOB_TIMEOUT_MS` fails the benchmark. Historical JSON/CSV artifacts in `web/bench/results/` are preserved as recorded runs; claims below distinguish what was measured in this environment.

Default runs use sampled verification: only some output units are independently recomputed on the coordinator, so zero mismatches is evidence for those sampled units, not full byte-for-byte verification of every tile. `SWARM_VERIFICATION=full` makes the coordinator recompute every accepted unit for every job; see the full-verification section below.

## Environment

| Component | Version/details |
| --- | --- |
| Date | 2026-11-29 for repeated post-fix runs; 2026-11-28 for preserved historical matrix |
| OS | Windows |
| Go | 1.27.4 windows/amd64 |
| Node frontend build | Vite 6.4.6 |
| Browser | Headless Chromium via Playwright 1.65.1; cross-browser e2e also covers Firefox 159.0 and WebKit 27.2 |
| Coordinator | `0.1.0-phase3`; sampled by default, `full` in the dedicated experiment |
| Bind address | `127.0.0.1:8080` |
| Network | Local loopback, plain HTTP/WS |
| State persistence | Disabled for benchmark runs |

## Recovery demo timing check

On December 2, two Mandelbrot sizes were run against the coordinator's Wi-Fi address. The coordinator and both Chromium worker contexts were on the same computer. Each condition used round-robin scheduling, sampled verification, one warm-up, and five measured runs. Both workers contributed in every two-worker run.

| Job | One browser worker | Two browser workers |
| --- | ---: | ---: |
| 256 × 256, 128 max iterations, 64 px tiles | 712 ms median | 209 ms median |
| 1024 × 768, 2,500 max iterations, 128 px tiles | 3.92 s median | 1.91 s median |

The small two-worker runs ranged from 37 to 369 ms. The raw report includes individual times, contribution counts, and zero verification mismatches across the measured runs. [Same-computer timing report](../web/bench/results/demo-scaling-2026-12-02.json)

### Laptop and phone over Wi-Fi

The laptop hosted the coordinator and one Chromium worker. A phone contributed through its browser over Wi-Fi. The workload settings and verification mode matched the table above. The paired medians use the first five jobs after the warm-up of the repeat series and include runs that needed recovery. The laptop-only baseline used a separate session with one warm-up and five measured runs.

| Job | Laptop alone | Laptop with phone connected | Paired runs requiring recovery |
| --- | ---: | ---: | ---: |
| Small | 706 ms | 735 ms | 3 of 5 |
| Large | 3.83 s | 3.80 s | 5 of 5 |

In the preliminary series, the five small measured jobs had a 263 ms median, with both devices contributing each time. The first two measured large jobs finished in 1.87 s and 2.07 s with both devices contributing. The next large run took 4.28 s and recovered two leases. During the repeat series the phone finished tiles in two of the five measured small runs. For all five measured large runs, the laptop completed every tile after the phone's leases were recovered. There were zero sampled verification mismatches across the measured jobs. [Wi-Fi timing report](../web/bench/results/demo-device-scaling-2026-12-02.json) · [Two-device procedure](demos.md#quick-recovery-demo)

## Worker traffic after removing dashboard broadcasts

On December 2, the before and after builds each ran ten consecutive 1024 × 768 Mandelbrot renders in a single session, with round-robin scheduling, sampled verification, one host dashboard and two Chromium workers on the same computer. The browser recorded incoming WebSocket payload bytes for the worker sockets.

| Worker measurement | Before | After |
| --- | ---: | ---: |
| Total received by both workers | 802.92 MB | 0.33 MB |
| Dashboard payload received by workers | 802.59 MB | 0 MB |
| Largest dashboard snapshot received by a worker | 42.12 MB | 0 MB |
| Jobs completed by both workers | 10 of 10 | 10 of 10 |
| Worker reconnects | 0 | 0 |

Neither version recorded sampled verification mismatches. This run reproduces the traffic growth in the old version. [Raw results](../web/bench/results/worker-traffic-2026-12-02.json)

### Physical phone retest

On December 3, the updated coordinator ran ten consecutive 1024 × 768 Mandelbrot renders in one Wi-Fi session. The laptop hosted the coordinator, a visible host dashboard, and one Chromium worker. The phone joined using the short invite and stayed ready through the final check. Each render used 128 px tiles, 2,500 max iterations, round-robin scheduling, and sampled verification.

- Both devices contributed to all ten jobs. The phone finished 237 of 480 tiles.
- The coordinator recorded zero phone reconnects, task recoveries, and sampled verification mismatches.
- The median wall-clock time was 1.90 s. The December 2 phone repeat had a 3.80 s median and needed recovery in all five measured large jobs. These are separate Wi-Fi sessions.

[Phone retest data](../web/bench/results/phone-reconnect-2026-12-03.json)

## Runner controls

| Variable | Default | Purpose |
| --- | --- | --- |
| `SWARM_WORKLOAD` | `mandelbrot` | `mandelbrot`, `montecarlo`, or `batch-image` |
| `SWARM_WORKER_COUNTS` | `1,2,4` | Real browser worker counts to measure |
| `SWARM_SCHEDULERS` / `SWARM_SCHEDULER` | `roundrobin` | One or more of `pull`, `static`, `roundrobin`, `adaptive` |
| `SWARM_TILES` / `SWARM_TILE` | `64` | Mandelbrot/image tile sizes in pixels |
| `SWARM_MAX_ITERS` / `SWARM_MAX_ITER` | `128` | Mandelbrot iteration counts |
| `SWARM_SOURCES` / `SWARM_SOURCE` | `checker` | `gradient`, `checker`, `noise` |
| `SWARM_FILTERS` / `SWARM_FILTER` | `invert` | `grayscale`, `invert`, `sepia`, `blur`, `edge` |
| `SWARM_SAMPLES_LIST` / `SWARM_SAMPLES` | `2000000` | Monte Carlo total sample counts |
| `SWARM_SAMPLES_PER_TASK_LIST` / `SWARM_SAMPLES_PER_TASK` | `100000` | Monte Carlo samples per task |
| `SWARM_WIDTH`, `SWARM_HEIGHT` | `256`, `256` | Raster dimensions |
| `SWARM_SEED` | `2026` | Deterministic workload seed |
| `SWARM_JOB_TIMEOUT_MS` | `180000` | Per-job completion timeout |
| `SWARM_BASE_URL` | `http://127.0.0.1:8080` | Coordinator base URL |
| `SWARM_REPS` | `1` | Measured repetitions per case (use >=5 for rigor) |
| `SWARM_WARMUPS` | `0` | Warmup jobs excluded from reported medians |
| `SWARM_FAULT_CLOSE_WORKERS` | `0` | Close the first N browser contexts after assignment; completion must include recovery |
| `SWARM_VERIFICATION` | `sampled` | `sampled` or `full`; forwarded to the coordinator and every benchmark job |

The plural form wins when both aliases are set. The runner multiplies the configured variants by every worker count, so the matrix size is intentional.

## Output format

Current CSV rows contain:

```text
workload,scheduler,tileSize,maxIter,source,filter,samples,samplesPerTask,
workers,verificationMode,faultCloseWorkers,reps,warmups,jobId,tasks,wallClockMsMedian,wallClockMsMin,wallClockMsMax,wallClockMsCV,
computeMsTotalMedian,queueMsTotalMedian,resultMsTotalMedian,verificationMs,
bytesTotal,unitsVerified,activeWorkers,recoveries,throughputUnit,throughputPerSecond,speedup
```

`speedup` is `wallClockMsMedian(1 worker) / wallClockMsMedian(N workers)` within the same workload/tile/source/filter/sample variant and verification mode. It is not a comparison against a non-browser baseline, physical-device baseline, or theoretical ideal; when the lowest tested worker count is not 1, the baseline is still the lowest tested count. Timestamped JSON retains raw per-rep runs, warmup counts, methodology metadata, and measured fields. `latest*.csv` files represent the most recent runner invocation; preserved comparison artifacts use `review-*.csv` names. Historical CSVs in `web/bench/results/` keep their original schema and are preserved.

## Post-fix repeated-run evidence (2026-11-29)

All rows below come from real headless Chromium contexts, a real coordinator, sampled verification, 1 warmup and 5 measured reps. Values are coordinator-reported medians. Raw runs and methodology are retained in timestamped JSON under `web/bench/results/`.

### Before/after identical configuration

The preserved pre-fix artifact `benchmark-mandelbrot-2026-11-28T12-26-51.622Z.json` used `256x256`, tile `64`, `maxIter=128`, `roundrobin` (16 tasks). The post-fix run used the identical workload and scheduler with 1 warmup + 5 reps (`benchmark-mandelbrot-2026-11-29T05-40-49.983Z.json`).

| Workers | Pre-fix single run | Post-fix median | Ratio (pre/post) |
| ---: | ---: | ---: | ---: |
| 1 | 2,829.11 ms | 87.44 ms | 32.35× |
| 2 | 1,367.02 ms | 68.78 ms | 19.88× |
| 4 | 660.09 ms | 74.57 ms | 8.85× |

All three post-fix runs had zero mismatches and the requested number of contributing workers. For this 16-task workload, the 2-worker median was fastest. The 4-worker median was about 6 ms slower than the 2-worker median and 13 ms faster than the 1-worker median.

### Scheduler comparison on the same workload

Post-fix medians from `review-policy-comparison.csv` / `benchmark-mandelbrot-2026-11-29T05-40-49.983Z.json`:

| Scheduler | 1 worker | 2 workers | 4 workers |
| --- | ---: | ---: | ---: |
| `pull` | 93.03 ms | 74.52 ms | 74.44 ms |
| `static` | 72.90 ms | 71.05 ms | 80.94 ms |
| `roundrobin` | 87.44 ms | 68.78 ms | 74.57 ms |
| `adaptive` | 74.16 ms | 77.43 ms | 94.75 ms |

Every case completed 16 tasks with zero mismatches and the requested active-worker count. With equal task sizes and similar local workers, `adaptive` showed no consistent advantage; these numbers do not support dynamic partitioning or network-aware claims.

### Task-size sensitivity

Post-fix `roundrobin` medians from `benchmark-mandelbrot-2026-11-29T05-39-10.894Z.json`:

| Tile | Tasks | 1 worker | 2 workers | 4 workers |
| ---: | ---: | ---: | ---: | ---: |
| 32 px | 64 | 1,155.92 ms | 117.00 ms | 196.56 ms |
| 64 px | 16 | 77.78 ms | 81.61 ms | 92.96 ms |
| 128 px | 4 | 87.99 ms | 75.37 ms | 63.62 ms |

The raw matrix is preserved in `benchmark-mandelbrot-2026-11-29T05-39-10.894Z.json`. The 32 px/1-worker case is slower because 64 tasks generate more than 120 inbound messages per second; the transport now backpressures instead of silently dropping a `TASK_RESULT` or `REQUEST_TASK`. Correctness was preserved (zero mismatches, all tasks completed), but this is a measured throughput trade-off of the current rate limit.

### Fault recovery

`benchmark-mandelbrot-2026-11-29T05-39-25.603Z.json` used 2 workers, closed the first browser context after task assignment, and required the job to complete through recovery:

| Median wall | Min | Max | CV | Recoveries (each rep) | Mismatches |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 245.26 ms | 211.72 ms | 279.32 ms | 0.1053 | 2 | 0 |

All 5 measured reps completed 16 tasks. The row is preserved in `web/bench/results/review-fault-recovery.csv` as well as the timestamped JSON. This is loopback fault injection in Chromium, not a physical multi-device failure test.

### Worker-loss recovery under all schedulers

`scripts/verify-recovery.ps1` repeated the fault injection with two browser contexts for all four schedulers (512×512, tile 128, `maxIter=10000`, one rep, sampled verification). Every job completed all 16 tasks with two recoveries, zero mismatches, and one contributing worker after the close. The final-source rows are in `review-recovery-all-schedulers-final.csv` and `benchmark-mandelbrot-2026-11-29T08-39-15.433Z.json`; the earlier pass remains in `review-recovery-all-schedulers.csv`:

| Scheduler | Wall clock | Tasks | After-loss active workers | Recoveries | Mismatches |
| --- | ---: | ---: | ---: | ---: | ---: |
| `pull` | 753.85 ms | 16 | 1 | 2 | 0 |
| `static` | 691.52 ms | 16 | 1 | 2 | 0 |
| `roundrobin` | 727.09 ms | 16 | 1 | 2 | 0 |
| `adaptive` | 742.17 ms | 16 | 1 | 2 | 0 |

The static row is the regression that previously stranded leased tasks: leased tasks removed from their reservation bucket at assignment time are now returned to shared spill on worker loss, in addition to reservations drained by `OnWorkerReleased`. The `0.0000` CV is expected because each case had one measured rep.

The same script was re-run after the third-review connection-ownership and rollback corrections. The freeze-source rows are preserved in `review-recovery-all-schedulers-third-review.csv` and `benchmark-mandelbrot-2026-11-29T09-24-09.055Z.json`; historical and second-review-final rows were not overwritten.

| Scheduler | Wall clock | Tasks | After-loss active workers | Recoveries | Mismatches |
| --- | ---: | ---: | ---: | ---: | ---: |
| `pull` | 775.56 ms | 16 | 1 | 2 | 0 |
| `static` | 692.61 ms | 16 | 1 | 2 | 0 |
| `roundrobin` | 689.26 ms | 16 | 1 | 2 | 0 |
| `adaptive` | 766.10 ms | 16 | 1 | 2 | 0 |

### Full verification under all schedulers

`scripts/verify-full.ps1` ran `SWARM_VERIFICATION=full` for all four schedulers with one and two browser contexts (64×64, tile 32, `maxIter=32`, one rep). Full verification recomputed all 4,096 output units for every job; mismatches were zero. The final-source rows are in `review-full-verification-final.csv` and `benchmark-mandelbrot-2026-11-29T08-39-47.600Z.json`; the earlier pass remains in `review-full-verification.csv`:

| Scheduler | 1 worker | 2 workers | Units verified (each job) | Mismatches |
| --- | ---: | ---: | ---: | ---: |
| `pull` | 10.86 ms | 7.56 ms | 4,096 | 0 |
| `static` | 12.32 ms | 7.37 ms | 4,096 | 0 |
| `roundrobin` | 11.02 ms | 8.74 ms | 4,096 | 0 |
| `adaptive` | 12.06 ms | 7.99 ms | 4,096 | 0 |

Single-rep CV is `0.0000` by definition; these rows establish full-verification correctness, not statistical performance ranking.

The script was re-run after the third-review corrections. The freeze-source rows are preserved in `review-full-verification-third-review.csv` and `benchmark-mandelbrot-2026-11-29T09-24-47.206Z.json`; older artifacts remain unchanged.

| Scheduler | 1 worker | 2 workers | Units verified (each job) | Mismatches |
| --- | ---: | ---: | ---: | ---: |
| `pull` | 10.59 ms | 7.01 ms | 4,096 | 0 |
| `static` | 14.77 ms | 7.73 ms | 4,096 | 0 |
| `roundrobin` | 10.37 ms | 9.73 ms | 4,096 | 0 |
| `adaptive` | 9.82 ms | 7.57 ms | 4,096 | 0 |

These are also single-rep correctness checks, not a performance ranking.

### LAN-address run

The coordinator was started with `-lan`, binding `0.0.0.0:8080` and advertising `http://192.168.1.7:8080`. `/api/config` reported `networkMode=lan` and that LAN URL. Four Chromium end-to-end tests passed against the LAN address, and `benchmark-mandelbrot-2026-11-29T05-59-41.356Z.json` / `review-lan-address.csv` recorded a 128x128, tile-64, `maxIter=128`, `roundrobin` run with 1 warmup and 5 measured reps:

| Workers | Median wall | Min | Max | CV | Active workers | Mismatches |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 27.80 ms | 26.41 ms | 29.08 ms | 0.0348 | 1 | 0 |
| 2 | 22.01 ms | 21.53 ms | 27.43 ms | 0.1390 | 2 | 0 |

This validates the LAN bind/advertise path from a browser on the same machine. It is not a physical multi-device or wide-area network measurement.

## Historical matrix run summary

| Workload | Schedulers | Variants | Worker counts | Real jobs |
| --- | --- | --- | --- | ---: |
| `mandelbrot` | `roundrobin`, `static` | 64/128 px tiles × 64/128 iterations | 1, 2, 4 | 24 |
| `batch-image` | `roundrobin`, `adaptive` | 64/128 px tiles × checker/noise × invert/edge | 1, 2, 4 | 48 |
| `montecarlo` | `roundrobin`, `pull` | 200k/400k samples at 50k per task | 1, 2, 4 | 12 |

All **84 jobs** completed with zero verification mismatches, zero retries, zero recoveries, and the requested number of contributing workers. Raster jobs wrote 262,144 accepted bytes per job; Monte Carlo jobs wrote 16 bytes for 200k samples and 32 bytes for 400k samples.

## Monte Carlo results

Representative rows from `web/bench/results/latest-montecarlo.csv`:

| Scheduler | Samples | Workers | Job ID | Wall clock | Compute total | Samples/s | Speedup |
| --- | ---: | ---: | --- | ---: | ---: | ---: | ---: |
| `roundrobin` | 200,000 | 1 | `f8b2b7a0d63644fb` | 668.74 ms | 7.30 ms | 299,071 | 1.000 |
| `roundrobin` | 200,000 | 2 | `030c791ce09e8ed4` | 299.81 ms | 11.90 ms | 667,094 | 2.231 |
| `roundrobin` | 200,000 | 4 | `1a0f5654c2acfb6e` | 191.36 ms | 9.20 ms | 1,045,145 | 3.495 |
| `roundrobin` | 400,000 | 1 | `0f4484eaf2883258` | 1,396.35 ms | 13.90 ms | 286,462 | 1.000 |
| `roundrobin` | 400,000 | 2 | `7f451ecaa06edc09` | 641.30 ms | 16.90 ms | 623,736 | 2.177 |
| `roundrobin` | 400,000 | 4 | `fc09e64c5f1907c3` | 290.14 ms | 25.70 ms | 1,378,626 | 4.813 |
| `pull` | 200,000 | 1 | `6893e355c55ee7c9` | 662.12 ms | 7.60 ms | 302,058 | 1.000 |
| `pull` | 200,000 | 2 | `95f972ca0b1631d8` | 302.39 ms | 11.60 ms | 661,395 | 2.190 |
| `pull` | 200,000 | 4 | `f31fb4fccd812e58` | 114.55 ms | 10.20 ms | 1,746,039 | 5.780 |
| `pull` | 400,000 | 1 | `fbe0dc7c80cd2598` | 1,394.90 ms | 13.40 ms | 286,758 | 1.000 |
| `pull` | 400,000 | 2 | `cf8d238027cdf1f1` | 654.64 ms | 16.50 ms | 611,020 | 2.131 |
| `pull` | 400,000 | 4 | `e677cf2518a99b0b` | 293.99 ms | 25.10 ms | 1,360,586 | 4.745 |

This run also validated the Go/JavaScript `mulberry32` parity fix: sampled verification accepted all compact Monte Carlo results instead of rejecting correct browser output.

## Batch image results

Representative rows from `web/bench/results/latest-batch-image.csv`:

| Scheduler | Tile | Source/filter | Workers | Job ID | Wall clock | Compute total | Pixels/s | Speedup |
| --- | ---: | --- | ---: | --- | ---: | ---: | ---: | ---: |
| `roundrobin` | 64 | `checker`/`invert` | 1 | `0aea297955cdde90` | 2,819.99 ms | 16.30 ms | 23,240 | 1.000 |
| `roundrobin` | 64 | `checker`/`invert` | 2 | `b697c253aea968d6` | 1,432.07 ms | 21.10 ms | 45,763 | 1.969 |
| `roundrobin` | 64 | `checker`/`invert` | 4 | `542eed4181b2daa7` | 690.86 ms | 26.70 ms | 94,861 | 4.082 |
| `roundrobin` | 64 | `checker`/`edge` | 1 | `3c9a0f8153fc9923` | 2,834.98 ms | 61.70 ms | 23,117 | 1.000 |
| `roundrobin` | 64 | `checker`/`edge` | 4 | `0194b566e5b9f0fb` | 722.73 ms | 91.80 ms | 90,679 | 3.923 |
| `adaptive` | 128 | `checker`/`invert` | 1 | `2fe3ec84cf1791e2` | 663.79 ms | 48.90 ms | 98,730 | 1.000 |
| `adaptive` | 128 | `checker`/`invert` | 4 | `94bb82d7d13c2b9b` | 136.36 ms | 56.60 ms | 480,617 | 4.868 |
| `adaptive` | 128 | `noise`/`edge` | 1 | `6e2fdcbf75d8d80a` | 687.03 ms | 96.30 ms | 95,390 | 1.000 |
| `adaptive` | 128 | `noise`/`edge` | 4 | `9b787bb08701244d` | 182.17 ms | 117.60 ms | 359,758 | 3.771 |

The full CSV includes all 16 source/filter/tile/scheduler combinations across all three worker counts. The `edge` filter has noticeably higher worker compute total than `invert`, but wall-clock time is still dominated by coordination overhead at 64 px tiles.

## Mandelbrot results

Representative rows from the preserved pre-fix artifact `web/bench/results/benchmark-mandelbrot-2026-11-28T12-26-51.622Z.json`. The post-fix loopback matrix is in `review-policy-comparison.csv`; the LAN-address run is preserved in `review-lan-address.csv`, and the final `latest-mandelbrot.csv` reflects the full-verification matrix shown above:

| Scheduler | Tile | Iterations | Workers | Job ID | Wall clock | Compute total | Pixels/s | Speedup |
| --- | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: |
| `roundrobin` | 64 | 128 | 1 | `c58c9d6f6a1a33f3` | 2,829.11 ms | 25.20 ms | 23,165 | 1.000 |
| `roundrobin` | 64 | 128 | 2 | `e3dba6c31e575bd6` | 1,367.02 ms | 38.80 ms | 47,941 | 2.070 |
| `roundrobin` | 64 | 128 | 4 | `74d9e0549f9d4592` | 660.09 ms | 66.00 ms | 99,283 | 4.286 |
| `roundrobin` | 128 | 128 | 1 | `95480818e1fe929d` | 662.40 ms | 60.20 ms | 98,938 | 1.000 |
| `roundrobin` | 128 | 128 | 4 | `2ffc57b9c8c00502` | 163.14 ms | 78.20 ms | 401,714 | 4.060 |
| `static` | 64 | 128 | 1 | `f1a61343dfdba513` | 2,825.40 ms | 36.50 ms | 23,195 | 1.000 |
| `static` | 64 | 128 | 4 | `a7946eb97c824917` | 691.26 ms | 52.20 ms | 94,806 | 4.087 |
| `static` | 128 | 128 | 1 | `1020337c4362432b` | 664.01 ms | 59.80 ms | 98,698 | 1.000 |
| `static` | 128 | 128 | 4 | `7767aa252ca221f2` | 169.79 ms | 87.40 ms | 385,971 | 3.911 |

## Interpretation

- In the preserved pre-fix matrix, larger tiles reduced task count from 16 to 4 and reduced per-task coordination overhead at one worker.
- In that same historical matrix, wall-clock speedups from 1 to 4 workers were generally between 3.6× and 4.9×. The post-fix repeated matrix does **not** show consistent scaling on the same small workload: medians ranged from 68.78 ms to 94.75 ms across schedulers and worker counts, with the 2-worker `roundrobin` case fastest. These are different measurement regimes and are reported separately, not merged.
- Worker-reported compute totals are much smaller than wall-clock time because the benchmark's tasks are small and the coordinator's lease/assignment/result path dominates. This overhead is measured, not hidden compute.
- Verification time is often 0.000 ms at CSV precision because it is measured in microseconds; the raw JSON reports preserve higher precision.
- Results are specific to one machine, one browser build, and loopback networking. Do not treat them as general performance guarantees.

## Reproducing

Default Mandelbrot run:

```powershell
.\scripts\benchmark.ps1
```

Expanded matrix example:

```powershell
$env:SWARM_WORKLOAD = 'batch-image'
$env:SWARM_WORKER_COUNTS = '1,2,4'
$env:SWARM_SCHEDULERS = 'roundrobin,adaptive'
$env:SWARM_TILES = '64,128'
$env:SWARM_SOURCES = 'checker,noise'
$env:SWARM_FILTERS = 'invert,edge'
.\scripts\benchmark.ps1
```

Monte Carlo example:

```powershell
$env:SWARM_WORKLOAD = 'montecarlo'
$env:SWARM_WORKER_COUNTS = '1,2,4'
$env:SWARM_SCHEDULERS = 'roundrobin,pull'
$env:SWARM_SAMPLES_LIST = '200000,400000'
$env:SWARM_SAMPLES_PER_TASK = '50000'
.\scripts\benchmark.ps1
```

Repeated post-fix comparison example:

```powershell
$env:SWARM_WORKLOAD = 'mandelbrot'
$env:SWARM_WORKER_COUNTS = '1,2,4'
$env:SWARM_SCHEDULERS = 'pull,static,roundrobin,adaptive'
$env:SWARM_TILES = '64'
$env:SWARM_MAX_ITERS = '128'
$env:SWARM_WIDTH = '256'
$env:SWARM_HEIGHT = '256'
$env:SWARM_REPS = '5'
$env:SWARM_WARMUPS = '1'
.\scripts\benchmark.ps1
```

Fault-recovery example:

```powershell
$env:SWARM_WORKER_COUNTS = '2'
$env:SWARM_MAX_ITERS = '10000'
$env:SWARM_FAULT_CLOSE_WORKERS = '1'
.\scripts\benchmark.ps1
```

Supported workload IDs are `mandelbrot`, `montecarlo`, and `batch-image`. The runner writes raw JSON with all measured fields and a compact CSV summary for each workload. Historical CSV/JSON artifacts are retained alongside the current `latest*.csv` files.
