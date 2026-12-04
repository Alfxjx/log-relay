[CmdletBinding(SupportsShouldProcess=$true)]
param(
    [string]$InstallDir = "C:\logrelay",
    [Parameter(Mandatory=$true)][string]$Server,
    [Parameter(Mandatory=$true)][string]$AgentToken,
    [string[]]$AllowPath,
    [switch]$AllowInsecure,
    [switch]$Force
)
$ErrorActionPreference = "Stop"
if (-not [Environment]::Is64BitOperatingSystem) {
    throw "This package requires 64-bit Windows."
}
if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Run this installer in an elevated PowerShell window."
}
if ($AgentToken -notmatch '^(lr_agt_)?[0-9a-fA-F]{64}$') {
    throw "AgentToken must be 64 hexadecimal characters or an lr_agt_ prefixed token."
}
if (-not $AllowInsecure -and $Server -notmatch '^https://') {
    throw "Use the HTTPS relay URL, for example https://relay.example.com (or pass -AllowInsecure for local HTTP)."
}
if (-not $AllowPath -or $AllowPath.Count -eq 0) {
    throw "Provide at least one existing log directory with -AllowPath."
}
foreach ($Path in $AllowPath) {
    if (-not (Test-Path -LiteralPath $Path -PathType Container)) {
        throw "Allowed directory does not exist: $Path"
    }
}
$PackageDir = $PSScriptRoot
if (-not (Test-Path -LiteralPath "$PackageDir\logrelay-agent.exe" -PathType Leaf)) {
    throw "Run this script from the unpacked agent package."
}
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$Service = Get-Service -Name "logrelay-agent" -ErrorAction SilentlyContinue
$ConfigPath = Join-Path $InstallDir "agent.yaml"
if ($Service) {
    Stop-Service -Name "logrelay-agent" -ErrorAction Stop
    Copy-Item -LiteralPath "$PackageDir\logrelay-agent.exe" -Destination "$InstallDir\logrelay-agent.exe" -Force
} else {
    Copy-Item -LiteralPath "$PackageDir\logrelay-agent.exe" -Destination "$InstallDir\logrelay-agent.exe"
}
New-Item -ItemType Directory -Force -Path "$InstallDir\work", "$InstallDir\logs" | Out-Null
if ((Test-Path -LiteralPath $ConfigPath) -and -not $Force) {
    Write-Host "Existing agent.yaml preserved."
} else {
    $PathLines = $AllowPath | ForEach-Object { '  - "' + ($_.Replace('\', '\\').Replace('"', '\"')) + '"' }
    $Config = @"
server: $Server
token: $AgentToken
agent_id: $env:COMPUTERNAME
poll_interval: 5s
work_dir: C:\logrelay\work
allow_paths:
$($PathLines -join "`r`n")
max_file_mb: 200
max_upload_mb: 500
max_total_mb: 2000
log:
  dir: C:\logrelay\logs
  level: info
"@
    [IO.File]::WriteAllText($ConfigPath, $Config, [Text.UTF8Encoding]::new($false))
}
if (-not $Service) {
    $BinaryPath = "`"$InstallDir\logrelay-agent.exe`" -c `"$ConfigPath`""
    & sc.exe create logrelay-agent binPath= $BinaryPath start= auto
    if ($LASTEXITCODE -ne 0) { throw "Failed to create logrelay-agent service." }
}
& sc.exe failure logrelay-agent reset= 86400 actions= restart/5000/restart/5000/restart/5000
if ($LASTEXITCODE -ne 0) { throw "Failed to configure service recovery." }
Start-Service -Name "logrelay-agent"
Get-Service -Name "logrelay-agent"
Write-Host "Agent installed. Log: $InstallDir\logs\agent.log"
Write-Host "On the development machine, run: logrelay-fetch --type ping --wait 30s"
