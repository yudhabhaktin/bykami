$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\signature.ps1"
$key = [Security.Cryptography.ECDsaCng]::new(256)
try {
    $q = $key.ExportParameters($false).Q
    $pem = '-----BEGIN PUBLIC KEY-----' + [Convert]::ToBase64String([byte[]]($P256Header + $q.X + $q.Y)) + '-----END PUBLIC KEY-----'
    $manifest = [Text.Encoding]::UTF8.GetBytes('{"type":"release","product":"bykami-booth","version":"1.0.1"}')
    [byte[]]$bytes = [Text.Encoding]::UTF8.GetBytes("bykami-booth-manifest-v1`n") + $manifest
    $signature = $key.SignData($bytes,[Security.Cryptography.HashAlgorithmName]::SHA256)
    if (!(Test-ReleaseSignature $pem $manifest $signature)) { throw 'Valid signature rejected' }
    $manifest[0] = 0
    if (Test-ReleaseSignature $pem $manifest $signature) { throw 'Tamper accepted' }
    Write-Host "PowerShell $($PSVersionTable.PSVersion) P-256 P1363 verify and tamper test passed"
} finally { $key.Dispose() }
exit 0
