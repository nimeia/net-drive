param(
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$dist = [IO.Path]::GetFullPath((Join-Path $root "dist"))
if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
}

$artifacts = @(
    (Join-Path $dist "store\DeveloperMount-$Version-x64.msi"),
    (Join-Path $dist "store-stage\DeveloperMount.exe"),
    (Join-Path $dist "store-stage\devmount-winfsp.exe")
)
foreach ($artifact in $artifacts) {
    if (-not (Test-Path -LiteralPath $artifact -PathType Leaf)) {
        throw "Partner Center pipeline input is missing: $artifact"
    }
}

$allSigned = @(
    $artifacts | Where-Object {
        (Get-AuthenticodeSignature -LiteralPath $_).Status -eq "Valid"
    }
).Count -eq $artifacts.Count

$common = @{
    Publisher = "nimeia"
    InstallerUrl = "https://downloads.example/developer-mount/$Version/DeveloperMount-$Version-x64.msi"
    CertificationServer = "certification.example:17890"
    CertificationToken = [guid]::NewGuid().ToString("N")
    Markets = @("engineering-smoke")
    SkipNetwork = $true
}

if (-not $allSigned) {
    $blocked = $false
    try {
        & (Join-Path $scriptDir "finalize-partner-center.ps1") @common
    }
    catch {
        if ($_.Exception.Message -like "*trusted Authenticode signature*") {
            $blocked = $true
        }
        else {
            throw
        }
    }
    if (-not $blocked) {
        throw "Unsigned final Partner Center submission was not blocked."
    }
}

$outputPath = [IO.Path]::GetFullPath((
    Join-Path $dist "store\partner-center-pipeline-smoke.json"
))
if (-not $outputPath.StartsWith(
    $dist + [IO.Path]::DirectorySeparatorChar,
    [StringComparison]::OrdinalIgnoreCase
)) {
    throw "Refusing to use an unexpected Partner Center smoke-test path."
}

try {
    $parameters = $common.Clone()
    $parameters.OutputPath = $outputPath
    $parameters.Force = $true
    if (-not $allSigned) {
        $parameters.AllowUnsignedEngineeringDraft = $true
    }
    & (Join-Path $scriptDir "finalize-partner-center.ps1") @parameters

    $draft = Get-Content -Raw -LiteralPath $outputPath | ConvertFrom-Json
    if (@($draft.availability.markets).Count -ne 1) {
        throw "Engineering submission draft did not preserve the selected market."
    }
    if (@($draft.listing.appFeatures).Count -lt 4) {
        throw "Engineering submission draft is missing product features."
    }
    if (@($draft.listing.screenshots).Count -ne 5) {
        throw "Engineering submission draft is missing screenshots."
    }
    if ([string]::IsNullOrWhiteSpace($draft.listing.licenseTerms)) {
        throw "Engineering submission draft is missing license terms."
    }
}
finally {
    if (Test-Path -LiteralPath $outputPath -PathType Leaf) {
        Remove-Item -LiteralPath $outputPath -Force
    }
}

Write-Host "Partner Center pipeline validation passed for Developer Mount $Version."
Write-Host "  Trusted release signatures present: $allSigned"
Write-Host "  Private smoke-test draft removed: $outputPath"
Write-Host "No certification token was printed."
