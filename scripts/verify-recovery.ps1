$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$original = Get-Location

try {
  Set-Location $root
  Write-Host '== worker-loss recovery under every scheduler =='

  $env:SWARM_WORKLOAD = 'mandelbrot'
  $env:SWARM_WORKER_COUNTS = '2'
  $env:SWARM_SCHEDULERS = 'pull,static,roundrobin,adaptive'
  $env:SWARM_WIDTH = '512'
  $env:SWARM_HEIGHT = '512'
  $env:SWARM_TILES = '128'
  $env:SWARM_MAX_ITERS = '10000'
  $env:SWARM_REPS = '1'
  $env:SWARM_WARMUPS = '0'
  $env:SWARM_FAULT_CLOSE_WORKERS = '1'
  $env:SWARM_VERIFICATION = 'sampled'

  & (Join-Path $PSScriptRoot 'benchmark.ps1')
  if ($LASTEXITCODE -ne 0) { throw "recovery verification failed with exit code $LASTEXITCODE" }
  Write-Host 'Worker-loss recovery passed for pull, static, roundrobin, and adaptive.'
} finally {
  Set-Location $original
}
