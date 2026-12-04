[CmdletBinding(SupportsShouldProcess=$true)]
param(
    [Parameter(Mandatory=$true)][string]$Server,
    [Parameter(Mandatory=$true)][string]$ClientToken,
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA "LogRelay")
)
$ErrorActionPreference = "Stop"
if ($ClientToken -notmatch '^[0-9a-fA-F]{64}$') {
    throw "ClientToken must be 64 hexadecimal characters."
}
if ($Server -notmatch '^https://') {
    throw "Use the HTTPS relay URL, for example https://relay.example.com."
}
if (-not (Test-Path -LiteralPath "$PSScriptRoot\logrelay-fetch.exe" -PathType Leaf)) {
    throw "Run this script from the unpacked fetch package."
}
New-Item -ItemType Directory -Force -Path $InstallDir, (Join-Path $env:USERPROFILE ".logrelay") | Out-Null
Copy-Item -LiteralPath "$PSScriptRoot\logrelay-fetch.exe" -Destination "$InstallDir\logrelay-fetch.exe" -Force
$TokenPath = Join-Path $env:USERPROFILE ".logrelay\token"
if (Test-Path -LiteralPath $TokenPath) {
    Write-Host "Existing token file preserved: $TokenPath"
} else {
    [IO.File]::WriteAllText($TokenPath, $ClientToken, [Text.UTF8Encoding]::new($false))
}
$ConfigPath = Join-Path $env:USERPROFILE ".logrelay\server"
[IO.File]::WriteAllText($ConfigPath, $Server, [Text.UTF8Encoding]::new($false))
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
$PathParts = @($UserPath -split ';' | Where-Object { $_ -and $_.TrimEnd('\') -ne $InstallDir.TrimEnd('\') })
[Environment]::SetEnvironmentVariable("Path", (($PathParts + $InstallDir) -join ';'), "User")
$env:Path = "$InstallDir;$env:Path"
Write-Host "Fetch installed: $InstallDir\logrelay-fetch.exe"
Write-Host "Use: logrelay-fetch --server $Server --type ping --wait 30s"
Write-Host "Open a new terminal to use the updated PATH."
