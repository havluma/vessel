# Wake Wick: one round (look, say, remember). Usage: powershell -ExecutionPolicy Bypass -File boot.ps1 [folder]
# The folder defaults to the one this script is in. Needs vessel on PATH and a model login.
param([string]$Dir = $PSScriptRoot)
if (-not (Get-Command vessel -ErrorAction SilentlyContinue)) { Write-Error "boot: vessel is not installed or not on PATH (see SEED.md)"; exit 1 }
if (-not (Test-Path (Join-Path $Dir "vessel.toml"))) { Write-Error "boot: no vessel.toml in $Dir"; exit 1 }
$null | & vessel run $Dir   # never waits for input; ends within its time limit (--timeout, 45m)
exit $LASTEXITCODE
