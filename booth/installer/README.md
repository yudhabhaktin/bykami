# Windows pilot installation

Panduan langkah demi langkah: [Pemasangan Booth by KAMI](../docs/installation-tutorial.md)

Use the physical console on one dedicated booth. Keep a separate local administrator account and recovery keyboard available. Schedule downtime, finish sessions, back up the Go data and sign out kiosk users. Run from a trusted, administrator-controlled copy of this entire folder in elevated **64-bit Windows PowerShell 5.1**. Use dedicated local NTFS paths with administrator-controlled parents. Never run a helper from a user-writable checkout.

## Before the visit

1. Follow the [release runbook](../docs/release.md#owner-runbook). Generate the P-256 key offline. Only the GitHub `release` environment gets the PKCS#8 private PEM in `BOOTH_RELEASE_KEY`. Put the same SPKI **public** PEM including headers in both Launcher and Supervisor `ReleaseKeys.ReleasePublicKeyPem` constants, API `BOOTH_RELEASE_PUBKEY`, and the installer’s single-quoted `$ReleasePublicKeyPem` string. Preserve the PEM newlines. Build and approve the signed release after filling the slots. Empty slots fail closed. Reserve `-PublicKeyFile` for isolated test assets.
2. Check Windows 11 Pro x64 build 22621+, TPM 2.0 enabled, Secure Boot, Defender, 5 GiB free on both volumes plus room for photos, BIOS power-on after AC loss, portrait 1080×1920 and wired networking with 4G fallback. Keep BitLocker and remote desktop off. For unsigned pilot executables turn Smart App Control **Off** in Windows Security → App & browser control. `-Force` only bypasses that check. It cannot unblock execution.
3. Install the DNP driver first. Create **DS-RX1** and **DS-RX1 cut** on the same printer. Set Printing Defaults and capture each queue on a matching bench system. Omit `-DevModeDir` to keep current defaults. Complete the [physical printer checks](../docs/hil-printer.md) after restore.

```powershell
New-Item -ItemType Directory C:\DNP -Force
rundll32 printui.dll,PrintUIEntry /Ss /n "DS-RX1" /a "C:\DNP\DS-RX1.dat"
rundll32 printui.dll,PrintUIEntry /Ss /n "DS-RX1 cut" /a "C:\DNP\DS-RX1 cut.dat"
```

## Install and enroll

Download `bykami-booth-<v>-setup.exe` from the console for interactive setup. It defaults to WIB and passes `-KioskUser Auto`. Run it with `--dry-run` to see the selected version and asset names without downloading them. Setup uses the stable version or, on a 404, the newest published non-prerelease booth tag on GitHub. Use `--version <v>` or the console’s manual pilot command to pin a specific version.

The PowerShell script itself defaults to WITA (`Singapore Standard Time`). **For Banyuwangi use WIB** as below. Confirm the outlet zone with the operator. Preview lists actions only. It skips preflight, asset reads and all machine changes. The self-test uses an ephemeral key.

```powershell
powershell.exe -NoProfile -File .\verify-selftest.ps1
.\install-booth.ps1 -DryRun -TimeZone 'SE Asia Standard Time' -DevModeDir C:\DNP -KioskUser Auto
.\install-booth.ps1 -TimeZone 'SE Asia Standard Time' -DevModeDir C:\DNP -KioskUser Auto -NoReboot
```

Stable uses `https://app.bykami.id/v1/booth/releases/stable`. An alternative HTTPS origin via `-ApiBaseUrl` also updates device.json. For a pinned pilot use the following **instead** with all three original [release assets](../docs/release.md#assets) in one directory. There is no public per-version endpoint.

```powershell
.\install-booth.ps1 -ReleaseDir C:\Pilot -Version 1.0.123 -TimeZone 'SE Asia Standard Time' -KioskUser Auto -NoReboot
```

A manager reauthenticates and issues one eight-character code valid for 60 minutes. Prefer enrollment on the physical operator screen. Hold the hidden corner for 3 seconds or press Ctrl+Shift+F12, set the initial local technician PIN in private if prompted, enter the technician PIN, select **Daftarkan booth**, and enter the code. Verify the outlet and online heartbeat. Never leave an uninitialized booth unattended.

For CLI enrollment append `-EnrollCode $code` during setup or use the sequence below for a stopped Supervisor. Read the code privately, keep transcription off and avoid literal codes in history. The short-lived code can be visible in process arguments. Use operator enrollment on audited hosts. Success prints only `enrolled <booth_id> <outlet-code>`. On HTTP 410 get a new code. Existing credentials survive a rejected exchange.

```powershell
$root = 'C:\Program Files\Bykami\Booth'
$data = "$env:ProgramData\Bykami\booth"
$v = (Get-Content "$root\state\current-version" -Raw).Trim()
$code = [Net.NetworkCredential]::new('', (Read-Host 'Enrollment code' -AsSecureString)).Password
Stop-Service BykamiBooth
try {
    & "$root\versions\$v\supervisor\Bykami.Booth.Supervisor.exe" --enroll $code --root $data
    if ($LASTEXITCODE) { throw 'Enrollment failed' }
} finally {
    Remove-Variable code
    Start-Service BykamiBooth
}
```

## Check before opening

`-Root` holds the stable Launcher, versions and protected state. `-DataRoot` holds booth.db, device.json, writable media, logs and DPAPI LocalMachine credentials. Its state junction exposes the same update.json. The service discovers its installed directory and both executables read state\data-root after OTA. Re-run with identical paths and the same release for repair. Omit spent codes. Use OTA for version changes. If setup fails after stopping Go, keep customers out until repair or reversal.

`-KioskUser Auto` requests a Windows-managed standard auto-logon account. A named `-KioskUser BoothUser` requires an existing enabled local standard user and manual sign-in. Omit the option or pass `-NoKiosk` to leave kiosk policy alone. Setup renders state\assigned-access.xml and uses a temporary SYSTEM scheduled task to apply and read back the MDM bridge configuration. To retry the rendered policy from the trusted installer directory, run the first two lines below. The remaining commands check a normal installation.

```powershell
. .\kiosk-task.ps1
Invoke-KioskTask 'C:\Program Files\Bykami\Booth\state'
Get-AssignedAccess
Get-Service BykamiBooth
sc.exe qc BykamiBooth
sc.exe qfailure BykamiBooth
sc.exe qfailureflag BykamiBooth
Get-Printer -Name 'DS-RX1*'
Get-TimeZone
Restart-Computer
```

Without `-NoReboot` the installer reboots automatically. Expect LocalSystem auto start, quoted versioned Supervisor, `reset= 3600 actions= restart/5000/restart/10000/run/60000`, command `"C:\Program Files\Bykami\Booth\Bykami.Booth.Launcher.exe" --rollback` and `failureflag 1`.

**Physical sign-off is mandatory.** [Microsoft’s XML reference](https://learn.microsoft.com/en-us/windows/configuration/assigned-access/configuration-file) describes v4 ClassicAppPath. Its [single-app example](https://learn.microsoft.com/en-us/windows/configuration/assigned-access/quickstart-kiosk) uses Edge. Generic Win32 Launcher and WPF child behavior on Pro remains unproven. Get-AssignedAccess may omit CSP profiles. Check AssignedAccess/Admin, automatic sign-in, Launcher → App, restart on exit, escape resistance and Ctrl+Alt+K breakout. If any fail, keep the booth closed. Remove the keyboard after testing.

Confirm kiosk notifications and touch keyboard stay off, camera desktop privacy allows capture, WER minidumps work, time sync works and Windows Update honors 06:00–00:00 active hours. Review deadlines and grace with the owner before enforcing any forced restart. Check the camera, real device bindings, printer defaults, 14-day log retention and network failover per [Appendix B](../docs/plan.md#appendix-b-windows-booth-hardening-checklist-installer-and-runbook). Vendor pack delivery remains separate.

Record dated [phase 6 drills](../docs/plan.md) before pilot acceptance. Cover (a) idle update within two minutes, (b) live-session deferral, (c) startup crash rollback within five minutes, (d) failed self-test blocks swap, (e) SCM recovery, (f) power loss during download and swap, (g) tamper and below-floor rejection, (h) GitHub outage, (i) PowerShell signature verification. Require 72 clean pilot hours before stable.

## Return to Go

Break out, sign out the kiosk and log in as local admin. Verify the old agent, driver bindings and data backup. Run the following from the installer folder with the original `-Root` if customized.

```powershell
.\switch-to-go.ps1
Get-Service bykami-agent,BykamiBooth
```

The helper clears this kiosk profile through SYSTEM, disables and stops native service and starts the existing Go service automatically. Power, update and other machine settings remain. Inspect common and per-user Startup folders. Restore each reviewed Chrome localhost:8899 kiosk link by removing its `.bykami-disabled` suffix. Reboot, sign into the Go user, run the Go doctor and test printing. Keep native files and data for investigation.
