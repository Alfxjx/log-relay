[CmdletBinding(SupportsShouldProcess=$true)]
param(
    [string]$InstallDir = "C:\logrelay",
    [switch]$RemoveData
)
$ErrorActionPreference = "Stop"
if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "Run this script in an elevated PowerShell window."
}
$Service = Get-Service -Name "logrelay-agent" -ErrorAction SilentlyContinue
if ($Service) {
    Stop-Service -Name "logrelay-agent" -ErrorAction SilentlyContinue
    $Process = Start-Process -FilePath "sc.exe" -ArgumentList @("delete", "logrelay-agent") -Wait -PassThru -NoNewWindow
    if ($Process.ExitCode -ne 0) { throw "Failed to delete logrelay-agent service." }
}
Write-Host "Agent service removed. Configuration, logs and work files were preserved in $InstallDir."
if ($RemoveData) {
    if ((Read-Host "Type DELETE to permanently remove $InstallDir") -eq "DELETE") {
        Remove-Item -LiteralPath $InstallDir -Recurse -Force
        Write-Host "Removed $InstallDir."
    } else {
        Write-Host "Data directory preserved."
    }
}
