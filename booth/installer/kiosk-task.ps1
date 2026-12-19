function Invoke-KioskTask([string]$StateDir, [switch]$Clear) {
    $helper = "$StateDir\apply-kiosk.ps1"
    Copy-Item -LiteralPath "$PSScriptRoot\apply-kiosk.ps1" -Destination $helper -Force
    $name = "Bykami-Kiosk-$([guid]::NewGuid())"
    $arguments = '-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' + $helper + '"'
    if ($Clear) { $arguments += ' -Clear' }
    $action = New-ScheduledTaskAction -Execute "$PSHOME\powershell.exe" -Argument $arguments
    Register-ScheduledTask -TaskName $name -Action $action -User SYSTEM -RunLevel Highest | Out-Null
    try {
        Start-ScheduledTask -TaskName $name
        $deadline = (Get-Date).AddMinutes(2)
        do {
            Start-Sleep -Seconds 1
            $info = Get-ScheduledTaskInfo -TaskName $name
            if ((Get-Date) -gt $deadline) { throw 'Assigned Access task timed out' }
        } while ($info.LastRunTime.Year -lt 2000 -or (Get-ScheduledTask -TaskName $name).State -ne 'Ready')
        if ($info.LastTaskResult -ne 0) { throw "SYSTEM Assigned Access failed ($($info.LastTaskResult)). Check AssignedAccess/Admin." }
    } finally { Unregister-ScheduledTask -TaskName $name -Confirm:$false }
    try { Get-AssignedAccess -ErrorAction Stop | Out-Host }
    catch { Write-Warning 'Get-AssignedAccess unavailable. SYSTEM verified CSP readback. Check console sign-in.' }
}
