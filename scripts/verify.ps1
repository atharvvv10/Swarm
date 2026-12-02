$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$env:Path = [System.Environment]::GetEnvironmentVariable('Path', 'Machine') + ';' + [System.Environment]::GetEnvironmentVariable('Path', 'User')
$original = Get-Location

# Windows PowerShell 5.1 turns native stderr into error records. Tooling such
# as Vite reports advisory warnings on stderr, so keep those non-terminating
# and judge success by the process exit code instead.
function Invoke-External {
  param([string]$Executable, [string[]]$Arguments)
  $previous = $ErrorActionPreference
  $code = 0
  try {
    $ErrorActionPreference = 'Continue'
    & $Executable @Arguments
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previous
  }
  if ($code -ne 0) {
    throw "command failed with exit code ${code}: $Executable $($Arguments -join ' ')"
  }
}

try {
  Set-Location $root

  Write-Host '== gofmt check =='
  $previous = $ErrorActionPreference
  try {
    $ErrorActionPreference = 'Continue'
    $unformatted = gofmt -l .
    $code = $LASTEXITCODE
  } finally {
    $ErrorActionPreference = $previous
  }
  if ($code -ne 0) { throw "gofmt failed with exit code $code" }
  if ($unformatted) { throw "unformatted Go files: $unformatted" }

  Write-Host '== go vet =='
  Invoke-External 'go' @('vet', './...')

  Write-Host '== go test =='
  Invoke-External 'go' @('test', './...')

  Write-Host '== go test -race =='
  # Race detection needs cgo and a C compiler. The local MinGW toolchain is
  # installed outside the user profile because GCC fails when its own library
  # paths contain spaces.
  $previousCGO = $env:CGO_ENABLED
  $previousCC = $env:CC
  $env:CGO_ENABLED = '1'
  if (Test-Path 'C:\mingw64\bin\gcc.exe') {
    $env:CC = 'C:\mingw64\bin\gcc.exe'
    $env:Path = 'C:\mingw64\bin;' + $env:Path
  }
  try {
    Invoke-External 'go' @('test', '-race', './...')
  } finally {
    $env:CGO_ENABLED = $previousCGO
    $env:CC = $previousCC
  }

  Write-Host '== frontend build =='
  Set-Location (Join-Path $root 'web')
  Invoke-External 'npm' @('run', 'build')

  Write-Host '== frontend unit tests =='
  Invoke-External 'npm' @('test')

  Write-Host '== install script review =='
  Invoke-External 'npm' @('install-scripts', 'ls')

  Write-Host '== dependency audit =='
  Invoke-External 'npm' @('audit', '--audit-level=moderate')

  Write-Host '== build release binary =='
  Set-Location $root
  Invoke-External 'go' @('build', '-o', 'swarm.exe', './cmd/swarm')
  Set-Location (Join-Path $root 'web')

  Write-Host '== browser end-to-end tests =='
  Invoke-External 'npm' @('run', 'test:e2e')

  Write-Host '== operator-auth end-to-end test =='
  Invoke-External 'npm' @('run', 'test:e2e:auth')

  Write-Host 'All checks passed.'
} finally {
  Set-Location $original
}
