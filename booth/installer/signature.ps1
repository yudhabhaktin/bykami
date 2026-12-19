# DER SubjectPublicKeyInfo for id-ecPublicKey, prime256v1, uncompressed point.
$P256Header = [byte[]](0x30,0x59,0x30,0x13,0x06,0x07,0x2a,0x86,0x48,0xce,0x3d,0x02,0x01,
    0x06,0x08,0x2a,0x86,0x48,0xce,0x3d,0x03,0x01,0x07,0x03,0x42,0x00,0x04)

function Test-ReleaseSignature([string]$Pem, [byte[]]$Manifest, [byte[]]$Signature) {
    if ($Pem.Trim() -notmatch '(?s)^-----BEGIN PUBLIC KEY-----(.+)-----END PUBLIC KEY-----$') {
        throw 'Set ReleasePublicKeyPem to the release SPKI public key.'
    }
    $der = [Convert]::FromBase64String($Matches[1])
    if ($der.Length -ne 91 -or [BitConverter]::ToString($der,0,27) -cne [BitConverter]::ToString($P256Header)) {
        throw 'Expected an uncompressed P-256 SPKI public key.'
    }
    if ($Signature.Length -ne 64) { return $false }
    $point = New-Object System.Security.Cryptography.ECPoint
    $point.X = [byte[]]$der[27..58]
    $point.Y = [byte[]]$der[59..90]
    $parameters = New-Object System.Security.Cryptography.ECParameters
    $parameters.Curve = [Security.Cryptography.ECCurve+NamedCurves]::nistP256
    $parameters.Q = $point
    $ecdsa = [Security.Cryptography.ECDsaCng]::new()
    try {
        $ecdsa.ImportParameters($parameters)
        [byte[]]$message = [Text.Encoding]::UTF8.GetBytes("bykami-booth-manifest-v1`n") + $Manifest
        return $ecdsa.VerifyData($message,$Signature,[Security.Cryptography.HashAlgorithmName]::SHA256)
    } finally { $ecdsa.Dispose() }
}
