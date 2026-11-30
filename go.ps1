[CmdletBinding()]
param(
    [string]$Module = "",
    [switch]$Check,
    [switch]$UseSolutions,
    [switch]$List,
    [switch]$OpenGuide,
    [switch]$Race
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $MyInvocation.MyCommand.Path

# Ensure local user-installed Go 1.27 is discoverable even in fresh shells
$UserGoBin = Join-Path $env:LOCALAPPDATA "Programs\Go\bin"
if ((Test-Path (Join-Path $UserGoBin "go.exe")) -and ($env:Path -notlike "*$UserGoBin*")) {
    $env:Path = "$UserGoBin;$env:Path"
}

if ($OpenGuide) {
    $GuideHtml = Join-Path $RepoRoot "docs\WORKSHOP.html"
    if (Test-Path $GuideHtml) {
        Start-Process $GuideHtml
        exit 0
    }
    Write-Error "Missing $GuideHtml"
    exit 1
}

if ($List) {
    & python (Join-Path $RepoRoot "scripts\eval_module.py") --list
    exit $LASTEXITCODE
}

if ($Check) {
    $CheckArgs = @((Join-Path $RepoRoot "scripts\verify_all.py"))
    if ($Race) { $CheckArgs += "--race" }
    & python @CheckArgs
    exit $LASTEXITCODE
}

$Target = if ([string]::IsNullOrWhiteSpace($Module)) { "all" } else { $Module }
$ArgsList = @((Join-Path $RepoRoot "scripts\eval_module.py"), $Target)
if ($UseSolutions) {
    $ArgsList += "--use-solutions"
}
if ($Race) {
    $ArgsList += "--race"
}
& python @ArgsList
exit $LASTEXITCODE
