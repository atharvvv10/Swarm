$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$original = Get-Location

try {
  Set-Location $root
  Write-Host '== full verification under every scheduler =='

  $env:SWARM_WORKLOAD = 'mandelbrot'
  $env:SWARM_WORKER_COUNTS = '1,2'
  $env:SWARM_SCHEDULERS = 'pull,static,roundrobin,adaptive'
  $env:SWARM_WIDTH = '64'
  $env:SWARM_HEIGHT = '64'
  $env:SWARM_TILES = '32'
  $env:SWARM_MAX_ITERS = '32'
  $env:SWARM_REPS = '1'
  $env:SWARM_WARMUPS = '0'
  $env:SWARM_FAULT_CLOSE_WORKERS = '0'
  $env:SWARM_VERIFICATION = 'full'

  & (Join-Path $PSScriptRoot 'benchmark.ps1')
  if ($LASTEXITCODE -ne 0) { throw "full verification run failed with exit code $LASTEXITCODE" }
  Write-Host 'Full verification passed for pull, static, roundrobin, and adaptive.'
} finally {
  Set-Location $original
}
