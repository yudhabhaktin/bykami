#Requires -RunAsAdministrator
param([string]$Root = 'C:\Program Files\Bykami\Booth')
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\kiosk-task.ps1"
Get-Service bykami-agent | Out-Null
if (Get-Process Bykami.Booth.App -ErrorAction SilentlyContinue) { throw 'Sign out the kiosk session first.' }
if (Test-Path -LiteralPath "$Root\state\assigned-access.xml") { Invoke-KioskTask "$Root\state" -Clear }
if (Get-Service BykamiBooth -ErrorAction SilentlyContinue) {
    Set-Service BykamiBooth -StartupType Disabled
    Stop-Service BykamiBooth
}
Set-Service bykami-agent -StartupType Automatic
Start-Service bykami-agent
Write-Host 'Restore reviewed .bykami-disabled Chrome shortcuts to .lnk and reboot.'
