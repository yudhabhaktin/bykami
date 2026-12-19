[CmdletBinding()]
param(
    [string]$Version, [string]$ReleaseDir,
    [string]$Root = 'C:\Program Files\Bykami\Booth',
    [string]$DataRoot = "$env:ProgramData\Bykami\booth",
    [string]$ApiBaseUrl = 'https://app.bykami.id',
    [string]$EnrollCode, [string]$DevModeDir, [string]$KioskUser,
    [string]$TimeZone = 'Singapore Standard Time', [string]$PublicKeyFile,
    [switch]$DryRun, [switch]$NoReboot, [switch]$NoKiosk, [switch]$Force
)
$ReleasePublicKeyPem = @'
-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEfPXq5QkTlXPBZUT/9WbUirc8wZiY
63sMCeoR3UKdGIB7pZup4YkiTQ5wgwmFIo4uGTyZyDySDW/JcXHTB1Dbwg==
-----END PUBLIC KEY-----
'@
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
. "$PSScriptRoot\signature.ps1"
. "$PSScriptRoot\kiosk-task.ps1"

function Invoke-Step([string]$Description, [scriptblock]$Action) {
    Write-Host $Description
    if (!$DryRun) { & $Action }
}
function Invoke-Checked {
    $exe = $args[0]
    $arguments = $args[1..($args.Count-1)]
    & $exe @arguments
    if ($LASTEXITCODE -ne 0) { throw "$exe failed ($LASTEXITCODE)" }
}
function Assert-Version([string]$Value) {
    if ($Value -cnotmatch '\A(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\z') { throw 'Expected major.minor.patch' }
    [void][version]$Value
}
function Assert-Preflight {
    $identity = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if (!$identity.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'Run as administrator' }
    if ($EnrollCode -and $EnrollCode.Trim() -notmatch '^[A-Za-z2-7]{8}$') { throw 'Expected 8 enrollment characters A-Z or 2-7' }
    $os = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
    if ($os.EditionID -ne 'Professional' -or [int]$os.CurrentBuildNumber -lt 22621 -or $env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {
        throw 'Requires x64 Windows PowerShell on Windows 11 Pro build 22621 or newer'
    }
    $chip = Get-CimInstance -Namespace root\cimv2\Security\MicrosoftTpm -ClassName Win32_Tpm
    if ($chip.SpecVersion -notmatch '^2\.0(,|$)' -or !$chip.IsEnabled_InitialValue) { throw 'Enable TPM 2.0 in firmware' }
    foreach ($path in $Root,$DataRoot) {
        if ([IO.DriveInfo]::new([IO.Path]::GetPathRoot($path)).AvailableFreeSpace -lt 5GB) { throw "Free at least 5 GiB on $path drive" }
    }
    $sac = (Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\CI\Policy' -ErrorAction SilentlyContinue).VerifiedAndReputablePolicyState
    if ($sac -ne 0) {
        Write-Warning 'Unsigned pilot: turn off Smart App Control in Windows Security > App & browser control > Smart App Control settings.'
        if (!$Force) { throw 'Smart App Control is enforced, evaluating or unknown. Verify before using -Force.' }
    }
    [void][TimeZoneInfo]::FindSystemTimeZoneById($TimeZone)
    if ((Get-TimeZone).Id -ne $TimeZone) { Write-Warning "Changing outlet time zone to $TimeZone" }
    if (Test-Path -LiteralPath "$DataRoot\state") {
        $existingState = Get-Item -LiteralPath "$DataRoot\state" -Force
        if ($existingState.LinkType -ne 'Junction' -or @($existingState.Target)[0] -ne $state) {
            throw 'Conflicting DataRoot\state. Inspect and preserve existing state before installation.'
        }
    }
    if (Get-Process Bykami.Booth.App,Bykami.Booth.Launcher -ErrorAction SilentlyContinue) { throw 'Sign out the kiosk first.' }
    foreach ($queue in $queues) {
        if (!(Get-Printer -Name $queue -ErrorAction SilentlyContinue)) { throw "Install DNP driver and create '$queue' first. See hil-printer.md." }
        if ($DevModeDir -and !(Test-Path -LiteralPath "$DevModeDir\$queue.dat" -PathType Leaf)) { throw "Missing $queue.dat" }
    }
    if ($applyKiosk -and $KioskUser -ne 'Auto') {
        if ($KioskUser -notmatch '^[a-zA-Z0-9_.-]+$') { throw 'Supply a local username or Auto' }
        $account = Get-LocalUser -Name $KioskUser
        if (!$account.Enabled -or (Get-LocalGroupMember -SID 'S-1-5-32-544').SID -contains $account.SID) {
            throw 'Use an enabled standard local kiosk user'
        }
    }
}
function Set-BoothDirectory($Path,$Rights) {
    [void][IO.Directory]::CreateDirectory($Path)
    if ((Get-Item -LiteralPath $Path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "Unexpected link at $Path" }
    $acl = New-Object Security.AccessControl.DirectorySecurity
    $acl.SetAccessRuleProtection($true,$false)
    foreach ($sid in 'S-1-5-18','S-1-5-32-544','S-1-5-32-545') {
        $principal = [Security.Principal.SecurityIdentifier]::new($sid)
        $access = if ($sid -eq 'S-1-5-32-545') { $Rights } else { 'FullControl' }
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($principal,$access,'ContainerInherit,ObjectInherit','None','Allow'))
    }
    if ($Path -eq $DataRoot) {
        # SQLite and device.json need writable files, without DELETE_CHILD on secrets.
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($principal,'CreateFiles,CreateDirectories','Allow'))
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($principal,'Modify','ObjectInherit','InheritOnly','Allow'))
    }
    Set-Acl -LiteralPath $Path -AclObject $acl
}
function Get-VerifiedRelease {
    if ($PublicKeyFile) { $key = [IO.File]::ReadAllText($PublicKeyFile) } else { $key = $ReleasePublicKeyPem }
    if ($ReleaseDir) {
        $prefix = "$ReleaseDir\bykami-booth-$Version.manifest"
        $bytes = [IO.File]::ReadAllBytes("$prefix.json")
        $signature = [IO.File]::ReadAllText("$prefix.sig")
        $expected = $Version
    } else {
        $offer = Invoke-RestMethod -UseBasicParsing -Uri "$ApiBaseUrl/v1/booth/releases/stable" -TimeoutSec 60
        $bytes = [Convert]::FromBase64String($offer.manifest_b64)
        $signature = $offer.signature_b64
        $expected = $offer.version
        $script:downloadUrls = @($offer.urls)
    }
    if (!(Test-ReleaseSignature $key $bytes ([Convert]::FromBase64String($signature)))) { throw 'Invalid release signature' }
    $m = [Text.Encoding]::UTF8.GetString($bytes) | ConvertFrom-Json
    Assert-Version $m.version
    Assert-Version $m.min_secure_version
    $asset = $m.files[0]
    if ($m.product -cne 'bykami-booth' -or $m.type -cne 'release' -or $m.version -cne $expected -or
        [version]$m.version -lt [version]$m.min_secure_version -or $m.files.Count -ne 1 -or
        $asset.name -cne "bykami-booth-$expected-win-x64.zip" -or $asset.size -le 0 -or $asset.sha256 -notmatch '^[a-f0-9]{64}$') {
        throw 'Invalid release identity, version, floor or file'
    }
    return $m
}
function Expand-Release($Destination) {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $asset = $manifest.files[0]
    $temp = "$versions\$([guid]::NewGuid()).zip"
    try {
        if ($ReleaseDir) { [IO.File]::Copy("$ReleaseDir\$($asset.name)",$temp) }
        else {
            $ok = $false
            foreach ($url in $downloadUrls) {
                if ($url -notmatch '^https://') { continue }
                try {
                    Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $temp -TimeoutSec 600
                    $ok = $true
                    break
                } catch { Write-Warning 'Release mirror failed' }
            }
            if (!$ok) { throw 'No working HTTPS release mirror' }
        }
        if ((Get-Item -LiteralPath $temp).Length -ne $asset.size -or (Get-FileHash -LiteralPath $temp -Algorithm SHA256).Hash -ne $asset.sha256) {
            throw 'Release size or SHA-256 mismatch'
        }
        $archive = [IO.Compression.ZipFile]::OpenRead($temp)
        try {
            foreach ($entry in $archive.Entries) {
                $name = $entry.FullName.Replace('/','\')
                if ([IO.Path]::IsPathRooted($name) -or $name.Contains(':') -or $name -match '(^|\\)\.\.([ .]*)(\\|$)') {
                    throw 'Unsafe release path'
                }
            }
        } finally { $archive.Dispose() }
        [IO.Compression.ZipFile]::ExtractToDirectory($temp,$Destination)
        foreach ($part in 'App','Supervisor','Launcher') {
            if (![IO.File]::Exists("$Destination\$part\Bykami.Booth.$part.exe")) { throw "Missing $part executable" }
        }
        if ((Get-FileHash -LiteralPath "$Destination\launcher\Bykami.Booth.Launcher.exe").Hash -ne $manifest.launcher_sha256) {
            throw 'Launcher hash mismatch'
        }
    } finally { if ([IO.File]::Exists($temp)) { [IO.File]::Delete($temp) } }
}

function Set-PolicyValue($Path,$Name,$Value) {
    if (!(Test-Path $Path)) { New-Item -Path $Path -Force | Out-Null }
    New-ItemProperty -Path $Path -Name $Name -PropertyType DWord -Value $Value -Force | Out-Null
}
function Set-Hardening {
    foreach ($power in 'ac','dc') {
        Invoke-Checked powercfg.exe /change "standby-timeout-$power" 0
        Invoke-Checked powercfg.exe /change "monitor-timeout-$power" 0
        Invoke-Checked powercfg.exe "/set${power}valueindex" SCHEME_CURRENT 2a737441-1930-4402-8d77-b2bebba308a3 48e6b7a6-50f5-4782-a5d4-53bb8f07e226 0
        Invoke-Checked powercfg.exe "/set${power}valueindex" SCHEME_CURRENT SUB_PCIEXPRESS ASPM 0
    }
    Invoke-Checked powercfg.exe /hibernate off
    Invoke-Checked powercfg.exe /setactive SCHEME_CURRENT
    $policy = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows'
    $update = @{ SetActiveHours=1; ActiveHoursStart=6; ActiveHoursEnd=0
        DeferFeatureUpdates=1; DeferFeatureUpdatesPeriodInDays=30 }
    foreach ($item in $update.GetEnumerator()) { Set-PolicyValue "$policy\WindowsUpdate" $item.Key $item.Value }
    Set-PolicyValue "$policy\Camera" AllowCamera 1
    Set-PolicyValue "$policy\AppPrivacy" LetAppsAccessCamera 1
    $camera = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore\webcam'
    if (!(Test-Path $camera)) { New-Item $camera -Force | Out-Null }
    Set-ItemProperty $camera -Name Value -Value Allow
    Set-PolicyValue "$policy\CloudContent" DisableSoftLanding 1
    foreach ($part in 'App','Supervisor','Launcher') {
        $wer = "HKLM:\SOFTWARE\Microsoft\Windows\Windows Error Reporting\LocalDumps\Bykami.Booth.$part.exe"
        Set-PolicyValue $wer DumpCount 5
        Set-PolicyValue $wer DumpType 1
    }
    Set-TimeZone -Id $TimeZone
    Set-Service W32Time -StartupType Automatic
    Start-Service W32Time
}
function Disable-Legacy {
    if (Get-Service bykami-agent -ErrorAction SilentlyContinue) {
        Set-Service bykami-agent -StartupType Disabled
        Stop-Service bykami-agent
    }
    Get-Process bykami-agent -ErrorAction SilentlyContinue | Stop-Process -Force
    $shell = New-Object -ComObject WScript.Shell
    $folders = @([Environment]::GetFolderPath('CommonStartup'))
    foreach ($profile in (Get-CimInstance Win32_UserProfile | Where-Object { !$_.Special })) {
        $folders += "$($profile.LocalPath)\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup"
    }
    foreach ($folder in $folders) {
        foreach ($file in (Get-ChildItem -LiteralPath $folder -Filter '*.lnk' -File -ErrorAction SilentlyContinue)) {
            $link = $shell.CreateShortcut($file.FullName)
            if ($link.TargetPath -like '*\chrome.exe' -and $link.Arguments -match '--kiosk\b' -and
                $link.Arguments -match '(localhost|127\.0\.0\.1):8899\b') {
                Rename-Item -LiteralPath $file.FullName -NewName ($file.Name + '.bykami-disabled')
            }
        }
    }
}
function Invoke-ServiceConfig([string]$Arguments) {
    # Pass one raw command line to preserve embedded quotes in SCM values on PS 5.1.
    $process = Start-Process "$env:SystemRoot\System32\sc.exe" -ArgumentList $Arguments -Wait -PassThru -NoNewWindow
    if ($process.ExitCode -ne 0) { throw "sc.exe failed ($($process.ExitCode))" }
}

if ([bool]$Version -ne [bool]$ReleaseDir) { throw 'Use -Version and -ReleaseDir together, or omit both for stable.' }
if ($Version) { Assert-Version $Version }
$ApiBaseUrl = $ApiBaseUrl.TrimEnd('/')
if ($ApiBaseUrl -notmatch '^https://[^/?#@\s]+$') { throw 'Use an HTTPS API origin' }
foreach ($path in $Root,$DataRoot) {
    if ($path -notmatch '^[A-Za-z]:\\[^"*?<>|:]+$') { throw 'Use dedicated absolute local directories' }
}
$Root = [IO.Path]::GetFullPath($Root).TrimEnd('\')
$DataRoot = [IO.Path]::GetFullPath($DataRoot).TrimEnd('\')
if ($Root.Length -le 3 -or $DataRoot.Length -le 3 -or
    "$Root\".StartsWith("$DataRoot\",[StringComparison]::OrdinalIgnoreCase) -or
    "$DataRoot\".StartsWith("$Root\",[StringComparison]::OrdinalIgnoreCase)) { throw 'Choose separate dedicated directories' }
if ($ReleaseDir) { $ReleaseDir = (Resolve-Path -LiteralPath $ReleaseDir).ProviderPath }
if ($PublicKeyFile) { $PublicKeyFile = (Resolve-Path -LiteralPath $PublicKeyFile).ProviderPath }
$queues = 'DS-RX1','DS-RX1 cut'
$applyKiosk = $KioskUser -and !$NoKiosk
$state = "$Root\state"
$versions = "$Root\versions"
$launcher = "$Root\Bykami.Booth.Launcher.exe"
$source = if ($ReleaseDir) { $ReleaseDir } else { "$ApiBaseUrl/v1/booth/releases/stable" }
if ($DryRun) { Write-Host 'DRY RUN: plan only, no probes, downloads or writes' }
Invoke-Step "Check admin, x64 Win11 Pro 22621+, TPM 2, 5 GiB, SAC, timezone, kiosk and DNP queues ($queues)" { Assert-Preflight }
Write-Host "Read $source and verify P-256 manifest, version and floor"
if (!$DryRun) {
    $manifest = Get-VerifiedRelease
    $Version = $manifest.version
} elseif (!$Version) { $Version = '<stable>' }
$target = "$versions\$Version"
$supervisor = "$target\supervisor\Bykami.Booth.Supervisor.exe"
$staging = "$versions\$([guid]::NewGuid()).staging"
Invoke-Step "Secure $Root and versions (Users RX), state (Users read). Check existing update state" {
    Set-BoothDirectory $Root ReadAndExecute
    Set-BoothDirectory $versions ReadAndExecute
    Set-BoothDirectory $state Read
    if (Test-Path -LiteralPath "$state\data-root") {
        if ([IO.File]::ReadAllText("$state\data-root").Trim() -ne $DataRoot) { throw 'Existing installation uses another DataRoot' }
    }
    if (Test-Path -LiteralPath "$state\update.json") {
        $prior = [IO.File]::ReadAllText("$state\update.json") | ConvertFrom-Json
        if ($prior.current -ne $Version -or $prior.pending -or $prior.stage -ne 'idle' -or
            $prior.bad -contains $Version -or ($prior.floor -and [version]$Version -lt [version]$prior.floor)) {
            throw 'Existing installation differs or has an active/failed update. Use OTA.'
        }
    }
}
Invoke-Step "Verify zip size, SHA-256, safe paths, three executables and Launcher hash before installing $target" {
    Expand-Release $staging
}
if ($DevModeDir) {
    foreach ($queue in $queues) {
        Invoke-Step "Restore $DevModeDir\$queue.dat to $queue" {
            $file = (Resolve-Path -LiteralPath "$DevModeDir\$queue.dat").ProviderPath
            $p = Start-Process rundll32.exe -ArgumentList "printui.dll,PrintUIEntry /Sr /n `"$queue`" /a `"$file`"" -Wait -PassThru
            if ($p.ExitCode) { throw "PrintUI failed for $queue" }
        }
    }
}
Invoke-Step 'Stop native service for repair. Stop and disable bykami-agent and rename Chrome kiosk Startup links' {
    if (Get-Service BykamiBooth -ErrorAction SilentlyContinue) { Stop-Service BykamiBooth }
    Disable-Legacy
}
Invoke-Step "Promote verified release, copy $launcher, set current-version and data-root, initialize missing update.json" {
    $backup = "$versions\$([guid]::NewGuid()).old"
    if ([IO.Directory]::Exists($target)) { [IO.Directory]::Move($target,$backup) }
    [IO.Directory]::Move($staging,$target)
    [IO.File]::Copy("$target\launcher\Bykami.Booth.Launcher.exe",$launcher,$true)
    [IO.File]::WriteAllText("$state\data-root",$DataRoot)
    [IO.File]::WriteAllText("$state\current-version",$Version)
    if (![IO.File]::Exists("$state\update.json")) {
        $initial = @{current=$Version; previous=$null; pending=$null; attempts=0; bad=@()
            floor=$manifest.min_secure_version; stage='idle'; since=$null; last_error=$null}
        [IO.File]::WriteAllText("$state\update.json",($initial | ConvertTo-Json))
    }
    if ([IO.Directory]::Exists($backup)) { [IO.Directory]::Delete($backup,$true) }
}
Invoke-Step "Prepare $DataRoot writable data directories, read-only secrets, state junction and device.json API $ApiBaseUrl" {
    Set-BoothDirectory $DataRoot ReadAndExecute
    Set-BoothDirectory "$DataRoot\secrets" Read
    # Expose the same atomic OTA state through the FR-OTA ProgramData path.
    $aliasPath = "$DataRoot\state"
    if (!(Test-Path -LiteralPath $aliasPath)) {
        New-Item -ItemType Junction -Path $aliasPath -Target $state | Out-Null
    }
    foreach ($dir in 'hot','sessions','unassigned','derived','sheets','clips','frames','logs') {
        Set-BoothDirectory "$DataRoot\$dir" Modify
    }
    $device = "$DataRoot\device.json"
    if ([IO.File]::Exists($device) -and ((Get-Item -LiteralPath $device -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Unexpected device.json link'
    }
    $settings = if ([IO.File]::Exists($device)) { [IO.File]::ReadAllText($device) | ConvertFrom-Json } else { [pscustomobject]@{} }
    if ($settings.api_base_url -cne $ApiBaseUrl) {
        $settings | Add-Member -NotePropertyName api_base_url -NotePropertyValue $ApiBaseUrl -Force
        $newDevice = "$DataRoot\$([guid]::NewGuid()).json"
        [IO.File]::WriteAllText($newDevice,($settings | ConvertTo-Json -Depth 50))
        if ([IO.File]::Exists($device)) { [IO.File]::Replace($newDevice,$device,"$newDevice.bak"); [IO.File]::Delete("$newDevice.bak") }
        else { [IO.File]::Move($newDevice,$device) }
    }
}
Invoke-Step "Configure automatic LocalSystem BykamiBooth ($supervisor), failureflag 1, reset 3600, restart 5s/10s then Launcher --rollback 60s" {
    $verb = if (Get-Service BykamiBooth -ErrorAction SilentlyContinue) { 'config' } else { 'create' }
    Invoke-ServiceConfig ($verb + ' BykamiBooth binPath= "\"' + $supervisor + '\"" start= auto obj= LocalSystem')
    Invoke-ServiceConfig ('failure BykamiBooth reset= 3600 actions= restart/5000/restart/10000/run/60000 command= "\"' + $launcher + '\" --rollback"')
    Invoke-ServiceConfig 'failureflag BykamiBooth 1'
}
Invoke-Step "Disable sleep/display timeout, hibernate, USB suspend and PCIe power savings. Update hours 06-00, defer features, allow camera, suppress notifications and tips, configure WER dumps, time sync and $TimeZone" { Set-Hardening }
if ($EnrollCode) {
    Invoke-Step 'Enroll via Supervisor as elevated user (code hidden)' {
        & $supervisor --enroll $EnrollCode --root $DataRoot
        if ($LASTEXITCODE) { throw 'Enrollment failed. Retry with a fresh code or use operator enrollment.' }
    }
} else { Write-Host 'Enroll on the operator screen: technician PIN > Daftarkan booth' }
if ($applyKiosk) {
    Invoke-Step "Render $state\assigned-access.xml for $KioskUser and $launcher, apply and verify as SYSTEM" {
        $account = if ($KioskUser -eq 'Auto') { '<AutoLogonAccount rs5:DisplayName="Bykami"/>' } else { "<Account>.\$KioskUser</Account>" }
        $template = [IO.File]::ReadAllText("$PSScriptRoot\assigned-access.xml.tmpl")
        $xml = $template.Replace('{{LAUNCHER}}',[Security.SecurityElement]::Escape($launcher)).Replace('{{ACCOUNT}}',$account)
        [void][xml]$xml
        [IO.File]::WriteAllText("$state\assigned-access.xml",$xml)
        Invoke-KioskTask $state
    }
}
Invoke-Step 'Start BykamiBooth' { Start-Service BykamiBooth }
if (!$NoReboot) { Invoke-Step 'Reboot computer' { Restart-Computer -Force } }
