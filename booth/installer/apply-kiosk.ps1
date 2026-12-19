param([switch]$Clear)
$ErrorActionPreference = 'Stop'
if (![Security.Principal.WindowsIdentity]::GetCurrent().IsSystem) { throw 'Requires SYSTEM' }
function Read-Policy {
    Get-CimInstance -Namespace root\cimv2\mdm\dmmap -ClassName MDM_AssignedAccess
}
$policy = Read-Policy
$path = "$PSScriptRoot\assigned-access.xml"
$xml = [IO.File]::ReadAllText($path)
$existing = [Net.WebUtility]::HtmlDecode($policy.Configuration)
if ($existing -and $existing -notlike '*0244927F-B3FD-4A92-9053-4E0521526E53*') {
    throw 'Unrelated Assigned Access profile already configured'
}
if ($Clear) {
    if (!$existing) { exit 0 }
    $policy.Configuration = $null
} else {
    $policy.Configuration = [Net.WebUtility]::HtmlEncode($xml)
}
Set-CimInstance -CimInstance $policy
$actual = [Net.WebUtility]::HtmlDecode((Read-Policy).Configuration)
if ($Clear) {
    if ($actual) { throw 'Assigned Access still present' }
} elseif ($actual -cne $xml) { throw 'Assigned Access readback mismatch' }
