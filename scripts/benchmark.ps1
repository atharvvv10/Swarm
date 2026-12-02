$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$env:Path = [System.Environment]::GetEnvironmentVariable('Path', 'Machine') + ';' + [System.Environment]::GetEnvironmentVariable('Path', 'User')
$original = Get-Location

try {
  Set-Location $root
  Write-Host 'Building coordinator and frontend...'
  go build -o swarm.exe ./cmd/swarm
  if ($LASTEXITCODE -ne 0) { throw 'coordinator build failed' }
  Push-Location (Join-Path $root 'web')
  try {
    npm run build
    if ($LASTEXITCODE -ne 0) { throw 'frontend build failed' }
  } finally { Pop-Location }

  $verification = if ($env:SWARM_VERIFICATION) { $env:SWARM_VERIFICATION } else { 'sampled' }
  if ($verification -notin @('sampled', 'full')) { throw "SWARM_VERIFICATION must be 'sampled' or 'full'" }

  $exe = Join-Path $root 'swarm.exe'
  $proc = Start-Process -FilePath $exe -ArgumentList @(
    '-addr', '127.0.0.1:8080', '-static', 'web/dist', '-verification', $verification
  ) -WorkingDirectory $root -PassThru -WindowStyle Hidden

  try {
    $healthy = $false
    for ($i = 0; $i -lt 100; $i++) {
      if ($proc.HasExited) { throw "coordinator exited with code $($proc.ExitCode)" }
      try {
        $null = Invoke-RestMethod -Uri 'http://127.0.0.1:8080/api/health' -TimeoutSec 1
        $healthy = $true
        break
      } catch {
        Start-Sleep -Milliseconds 200
      }
    }
    if (-not $healthy) { throw 'coordinator did not become healthy' }

    Set-Location (Join-Path $root 'web')
    npm run bench
    if ($LASTEXITCODE -ne 0) { throw 'benchmark failed' }
    if ($proc.HasExited) { throw "coordinator exited with code $($proc.ExitCode)" }
  } finally {
    if (-not $proc.HasExited) { Stop-Process -Id $proc.Id -Force }
  }
} finally {
  Set-Location $original
}
