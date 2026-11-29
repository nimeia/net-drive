param(
    [string]$TimestampUrl = "http://timestamp.digicert.com"
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$dist = [IO.Path]::GetFullPath((Join-Path $root "dist"))
$testID = [guid]::NewGuid().ToString("N")
$temporaryDirectory = [IO.Path]::GetFullPath((Join-Path $dist "signing-smoke-$testID"))
if (-not $temporaryDirectory.StartsWith(
    $dist + [IO.Path]::DirectorySeparatorChar,
    [StringComparison]::OrdinalIgnoreCase
)) {
    throw "Refusing to use an unexpected signing smoke-test path."
}

$certificate = $null
$passwordText = "LocalSigningSmoke-$testID"
$password = ConvertTo-SecureString $passwordText -AsPlainText -Force
New-Item -ItemType Directory -Path $temporaryDirectory -Force | Out-Null

try {
    $certificate = New-SelfSignedCertificate `
        -Type CodeSigningCert `
        -Subject "CN=Developer Mount Local Signing Test $testID" `
        -CertStoreLocation "Cert:\CurrentUser\My" `
        -NotAfter (Get-Date).AddDays(1) `
        -KeyExportPolicy Exportable `
        -HashAlgorithm SHA256

    $pfxPath = Join-Path $temporaryDirectory "local-signing-test.pfx"
    Export-PfxCertificate `
        -Cert $certificate `
        -FilePath $pfxPath `
        -Password $password | Out-Null

    $files = @(
        (Join-Path $temporaryDirectory "DeveloperMount.exe"),
        (Join-Path $temporaryDirectory "devmount-winfsp.exe"),
        (Join-Path $temporaryDirectory "DeveloperMount-0.9.0-x64.msi")
    )
    Copy-Item -LiteralPath `
        (Join-Path $root "dist\store-stage\DeveloperMount.exe"),`
        (Join-Path $root "dist\store-stage\devmount-winfsp.exe"),`
        (Join-Path $root "dist\store\DeveloperMount-0.9.0-x64.msi") `
        -Destination $temporaryDirectory `
        -Force

    & (Join-Path $scriptDir "sign-windows.ps1") `
        -Files $files `
        -PfxPath $pfxPath `
        -PfxPassword $passwordText `
        -TimestampUrl $TimestampUrl `
        -AllowUntrustedTestCertificate

    $results = @()
    foreach ($file in $files) {
        $signature = Get-AuthenticodeSignature -LiteralPath $file
        if ($null -eq $signature.SignerCertificate) {
            throw "No signer certificate was embedded in $file."
        }
        if ($null -eq $signature.TimeStamperCertificate) {
            throw "No trusted timestamp was embedded in $file."
        }
        $results += [ordered]@{
            File = [IO.Path]::GetFileName($file)
            SignaturePresent = $true
            TimestampPresent = $true
            ExpectedLocalTrustStatus = $signature.Status.ToString()
        }
    }

    [ordered]@{
        TestCertificateTrusted = $false
        Files = $results
        CertificateCleanupRequired = $true
    } | ConvertTo-Json -Depth 5
}
finally {
    if ($certificate) {
        $certificatePath = "Cert:\CurrentUser\My\$($certificate.Thumbprint)"
        if (Test-Path -LiteralPath $certificatePath) {
            Remove-Item -LiteralPath $certificatePath -Force
        }
    }
    if (Test-Path -LiteralPath $temporaryDirectory) {
        $resolved = [IO.Path]::GetFullPath($temporaryDirectory)
        if (-not $resolved.StartsWith(
            $dist + [IO.Path]::DirectorySeparatorChar,
            [StringComparison]::OrdinalIgnoreCase
        )) {
            throw "Refusing to clean an unexpected signing smoke-test path."
        }
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
