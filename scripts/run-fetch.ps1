param([Parameter(ValueFromRemainingArguments=$true)][string[]]$Arguments)
$ErrorActionPreference = "Stop"
$ServerPath = Join-Path $env:USERPROFILE ".logrelay\server"
if (-not (Test-Path -LiteralPath $ServerPath -PathType Leaf)) {
    throw "Run install-fetch.ps1 first to configure the relay server."
}
$Server = [IO.File]::ReadAllText($ServerPath).Trim()
& "$PSScriptRoot\logrelay-fetch.exe" --server $Server @Arguments
exit $LASTEXITCODE
