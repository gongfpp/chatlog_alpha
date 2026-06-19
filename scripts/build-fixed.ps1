param(
    [int]$FixedNumber = 0,
    [string]$OutputPath = "",
    [string]$ToolsRoot = "",
    [switch]$SkipTests,
    [switch]$DryRun
)

$ErrorActionPreference = "Stop"

function Resolve-ExistingPath {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$Description
    )
    $resolved = Resolve-Path -LiteralPath $Path -ErrorAction SilentlyContinue
    if (-not $resolved) {
        throw "$Description not found: $Path"
    }
    return $resolved.Path
}

function Next-FixedNumber {
    param([string]$BinDir)
    $max = 0
    if (Test-Path -LiteralPath $BinDir) {
        Get-ChildItem -LiteralPath $BinDir -Filter "chatlog-fixed*.exe" -File | ForEach-Object {
            if ($_.BaseName -match '^chatlog-fixed(\d+)$') {
                $n = [int]$Matches[1]
                if ($n -gt $max) {
                    $max = $n
                }
            }
        }
    }
    return ($max + 1)
}

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot = Resolve-ExistingPath (Join-Path $ScriptDir "..") "repository root"

if ([string]::IsNullOrWhiteSpace($ToolsRoot)) {
    $ToolsRoot = Join-Path $RepoRoot "..\.tools"
}
$ToolsRoot = Resolve-ExistingPath $ToolsRoot "tools root"

$GoExe = Join-Path $ToolsRoot "go\bin\go.exe"
$GoExe = Resolve-ExistingPath $GoExe "go.exe"

$PreferredGCCBin = Join-Path $ToolsRoot "w64devkit-2.0-extract\w64devkit\bin"
$FallbackGCCBin = Join-Path $ToolsRoot "w64devkit\bin"
if (Test-Path -LiteralPath (Join-Path $PreferredGCCBin "gcc.exe")) {
    $GCCBin = Resolve-ExistingPath $PreferredGCCBin "preferred w64devkit gcc bin"
} else {
    $GCCBin = Resolve-ExistingPath $FallbackGCCBin "w64devkit gcc bin"
}

$BinDir = Join-Path $RepoRoot "bin"
if ($FixedNumber -le 0) {
    $FixedNumber = Next-FixedNumber $BinDir
}
if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $OutputPath = Join-Path $BinDir ("chatlog-fixed{0}.exe" -f $FixedNumber)
}
if (-not [System.IO.Path]::IsPathRooted($OutputPath)) {
    $OutputPath = Join-Path $RepoRoot $OutputPath
}

$CacheDir = Join-Path $RepoRoot ".gocache"
$TelemetryDir = Join-Path $RepoRoot ".gotelemetry"
$Version = "fixed$FixedNumber"

try {
    $GitVersion = & git -C $RepoRoot describe --tags --always --dirty="-dev" 2>$null
    if (-not [string]::IsNullOrWhiteSpace($GitVersion)) {
        $Version = "$GitVersion-fixed$FixedNumber"
    }
} catch {
    $Version = "fixed$FixedNumber"
}

$Plan = [ordered]@{
    repo_root     = $RepoRoot
    tools_root    = $ToolsRoot
    go            = $GoExe
    gcc_bin       = $GCCBin
    cc            = (Join-Path $GCCBin "gcc.exe")
    compiler_path = $GCCBin
    output        = $OutputPath
    version       = $Version
    skip_tests    = [bool]$SkipTests
    cgo_enabled   = "1"
    go_cache      = $CacheDir
    telemetry_dir = $TelemetryDir
}

if ($DryRun) {
    $Plan | ConvertTo-Json -Depth 3
    exit 0
}

New-Item -ItemType Directory -Force -Path $BinDir, $CacheDir, $TelemetryDir | Out-Null

$env:Path = "$GCCBin;$([System.IO.Path]::GetDirectoryName($GoExe));$env:Path"
$env:CC = Join-Path $GCCBin "gcc.exe"
$env:COMPILER_PATH = $GCCBin
$env:CGO_ENABLED = "1"
$env:GOCACHE = $CacheDir
$env:GOTELEMETRY = "off"
$env:GOTELEMETRYDIR = $TelemetryDir
$env:GOTOOLCHAIN = "local"

Push-Location $RepoRoot
try {
    if (-not $SkipTests) {
        & $GoExe test ./...
        if ($LASTEXITCODE -ne 0) {
            throw "go test failed with exit code $LASTEXITCODE"
        }
    }

    $ldflags = '-X "github.com/sjzar/chatlog/pkg/version.Version=' + $Version + '" -w -s'
    & $GoExe build -trimpath -ldflags $ldflags -o $OutputPath main.go
    if ($LASTEXITCODE -ne 0) {
        throw "go build failed with exit code $LASTEXITCODE"
    }

    Write-Host ("built: {0}" -f $OutputPath)
    Write-Host ("version: {0}" -f $Version)
} finally {
    Pop-Location
}
