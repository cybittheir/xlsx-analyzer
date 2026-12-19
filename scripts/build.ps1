param(
    [string]$Version = "",
    [string]$Build = "",
    [switch]$Bump,
    [string]$Output = "dist/xlsx-analyzer.exe"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$versionFile = Join-Path $root "version.json"
$meta = Get-Content $versionFile -Raw -Encoding UTF8 | ConvertFrom-Json
$version = if ($Version) { $Version } else { [string]$meta.version }
# В PowerShell имена переменных не чувствительны к регистру, поэтому
# сохраняем параметры в отдельные переменные до присваивания $build.
$requestedVersion = [string]$Version
$requestedBuild = [string]$Build
$build = if ($requestedBuild) {
    $requestedBuild
} elseif ($Bump) {
    [string]([int]$meta.build + 1)
} else {
    [string]$meta.build
}
$date = Get-Date -Format "yyyy-MM-dd"

if ($requestedVersion -or $requestedBuild -or $Bump) {
    $meta.version = $version
    $meta.build = [int]$build
    $meta.date = $date
    $meta | ConvertTo-Json | Set-Content $versionFile -Encoding UTF8
}

$commit = "local"
try {
    $gitCommit = & git rev-parse --short HEAD 2>$null
    if ($LASTEXITCODE -eq 0 -and $gitCommit) {
        $commit = $gitCommit.Trim()
    }
} catch {
}

$ldflags = "-s -w " +
    "-X 'xlsx-analyzer/internal/version.Version=$version' " +
    "-X 'xlsx-analyzer/internal/version.Build=$build' " +
    "-X 'xlsx-analyzer/internal/version.BuildDate=$date' " +
    "-X 'xlsx-analyzer/internal/version.Commit=$commit'"

Write-Host "Сборка XLSX Analyzer $version (build $build, $date, $commit)"
& go build -trimpath -ldflags $ldflags -o $Output ./cmd/xlsx-analyzer
if ($LASTEXITCODE -ne 0) {
    exit $LASTEXITCODE
}
Write-Host "Готово: $Output"
