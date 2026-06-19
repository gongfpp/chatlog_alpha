$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$pathItems = @()
$go126 = Join-Path $root '.cache\go1.26.4\go\bin'
$go124 = Join-Path $root '.cache\go1.24.0\go\bin'
$gcc14 = Join-Path $root '.cache\w64devkit-1.23.0\w64devkit\bin'
$gccLatest = Join-Path $root '.cache\w64devkit\w64devkit\bin'

if (Test-Path $go126) { $pathItems += $go126 }
elseif (Test-Path $go124) { $pathItems += $go124 }

if (Test-Path $gcc14) {
  $pathItems += $gcc14
  $env:CGO_ENABLED = '1'
} elseif (Test-Path $gccLatest) {
  $pathItems += $gccLatest
  $env:CGO_ENABLED = '1'
}

if ($pathItems.Count -gt 0) {
  $env:PATH = ($pathItems -join ';') + ';' + $env:PATH
}

if (-not $env:GOCACHE) {
  $env:GOCACHE = Join-Path $root '.gocache'
}
if (-not $env:GOMODCACHE) {
  $env:GOMODCACHE = Join-Path $root '.gopath\pkg\mod'
}
if (-not $env:TASK_CENTER_AUDIT_ADDR) {
  $env:TASK_CENTER_AUDIT_ADDR = '127.0.0.1:5030'
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
  throw 'go was not found. Install Go or keep the local .cache Go toolchain available.'
}

go run .\scripts\task_center_audit_server.go
