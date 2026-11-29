param(
    [Parameter(Mandatory = $true)]
    [string[]]$Files,
    [string]$CertificateThumbprint = "",
    [string]$PfxPath = "",
    [string]$PfxPassword = "",
    [string]$TimestampUrl = "http://timestamp.digicert.com",
    [switch]$RequireSignature,
    [switch]$AllowUntrustedTestCertificate
)

$ErrorActionPreference = "Stop"

function Find-SignTool {
    $command = Get-Command signtool.exe -ErrorAction SilentlyContinue
    if ($command) {
        return $command.Source
    }

    $sdkRoot = "C:\Program Files (x86)\Windows Kits\10\bin"
    if (Test-Path -LiteralPath $sdkRoot) {
        $candidate = Get-ChildItem -LiteralPath $sdkRoot -Recurse -File -Filter signtool.exe |
            Where-Object { $_.FullName -match '\\x64\\signtool\.exe$' } |
            Sort-Object FullName -Descending |
            Select-Object -First 1
        if ($candidate) {
            return $candidate.FullName
        }
    }

    throw "signtool.exe was not found. Install the Windows SDK signing tools."
}

$resolvedFiles = @()
foreach ($file in $Files) {
    if (-not (Test-Path -LiteralPath $file -PathType Leaf)) {
        throw "Signing input does not exist: $file"
    }
    $resolvedFiles += [IO.Path]::GetFullPath($file)
}

$hasThumbprint = -not [string]::IsNullOrWhiteSpace($CertificateThumbprint)
$hasPfx = -not [string]::IsNullOrWhiteSpace($PfxPath)
if ($hasThumbprint -and $hasPfx) {
    throw "Specify either CertificateThumbprint or PfxPath, not both."
}
if ($hasPfx -and -not (Test-Path -LiteralPath $PfxPath -PathType Leaf)) {
    throw "PFX file does not exist: $PfxPath"
}

$signTool = Find-SignTool
if (-not $hasThumbprint -and -not $hasPfx) {
    $invalid = @(
        $resolvedFiles | Where-Object {
            (Get-AuthenticodeSignature -LiteralPath $_).Status -ne "Valid"
        }
    )
    if ($RequireSignature -and $invalid.Count -gt 0) {
        throw "A trusted signing certificate is required. Unsigned files: $($invalid -join ', ')"
    }
    if ($invalid.Count -gt 0) {
        Write-Warning "No signing certificate was provided. Local unsigned artifacts will not be accepted by Microsoft Store."
    }
    return
}

foreach ($file in $resolvedFiles) {
    $arguments = @("sign", "/v", "/fd", "SHA256", "/tr", $TimestampUrl, "/td", "SHA256")
    if ($hasThumbprint) {
        $normalizedThumbprint = $CertificateThumbprint.Replace(" ", "")
        $arguments += @("/sha1", $normalizedThumbprint)
    }
    else {
        $arguments += @("/f", [IO.Path]::GetFullPath($PfxPath))
        if (-not [string]::IsNullOrEmpty($PfxPassword)) {
            $arguments += @("/p", $PfxPassword)
        }
    }
    $arguments += $file

    & $signTool @arguments
    if ($LASTEXITCODE -ne 0) {
        throw "signtool.exe failed for $file"
    }

    $signature = Get-AuthenticodeSignature -LiteralPath $file
    if ($signature.Status -ne "Valid") {
        $testSignaturePresent =
            $AllowUntrustedTestCertificate -and
            $null -ne $signature.SignerCertificate -and
            $null -ne $signature.TimeStamperCertificate
        if (-not $testSignaturePresent) {
            throw "Signature verification failed for $file`: $($signature.StatusMessage)"
        }
        Write-Warning "Accepted an explicitly requested untrusted local test signature for $file."
    }
}

Write-Host "Signed and verified $($resolvedFiles.Count) Windows artifact(s)."
