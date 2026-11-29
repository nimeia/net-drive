param(
    [string]$SubmissionPath = "",
    [switch]$SkipNetwork,
    [switch]$RequireSignature
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
if ([string]::IsNullOrWhiteSpace($SubmissionPath)) {
    $SubmissionPath = Join-Path $root "dist\store\DeveloperMount-$version-partner-center.json"
}
$SubmissionPath = [IO.Path]::GetFullPath($SubmissionPath)
if (-not (Test-Path -LiteralPath $SubmissionPath -PathType Leaf)) {
    throw "Partner Center submission file does not exist: $SubmissionPath"
}

$submission = Get-Content -Raw -LiteralPath $SubmissionPath | ConvertFrom-Json
$serialized = $submission | ConvertTo-Json -Depth 10
$placeholderPatterns = @(
    "DOWNLOAD_HOST",
    "CERTIFICATION_SERVER_HOST",
    "CERTIFICATION_TOKEN",
    "PUBLISHER_DISPLAY_NAME",
    "PUBLISHER_MARKETS",
    "RELEASE_SHA256"
)
foreach ($placeholder in $placeholderPatterns) {
    if ($serialized.Contains($placeholder, [StringComparison]::Ordinal)) {
        throw "Partner Center submission still contains placeholder: $placeholder"
    }
}

if ($submission.version -notmatch '^\d+\.\d+\.\d+$') {
    throw "Submission version is not a valid three-part MSI version."
}
if ([string]::IsNullOrWhiteSpace($submission.publisher)) {
    throw "Submission publisher is empty."
}
if ($submission.package.type -ne "MSI" -or $submission.package.architecture -ne "x64") {
    throw "Submission package must be an x64 MSI."
}
if ($submission.package.url -notmatch '^https://') {
    throw "Installer URL must use HTTPS."
}
if ($submission.package.url -notmatch '\.msi(?:[?#].*)?$') {
    throw "Installer URL must point directly to an MSI."
}
if (-not $submission.package.url.Contains(
    "/$($submission.version)/",
    [StringComparison]::OrdinalIgnoreCase
)) {
    throw "Installer URL must contain a version-specific path segment."
}
if ($submission.package.sha256 -notmatch '^[a-fA-F0-9]{64}$') {
    throw "Installer SHA-256 is invalid."
}
if ($submission.package.silentInstallParameters -ne "/qn /norestart") {
    throw "Silent install parameters must be /qn /norestart."
}
if ($submission.listing.privacyPolicyUrl -notmatch '^https://' -or
    $submission.listing.supportUrl -notmatch '^https://' -or
    $submission.listing.websiteUrl -notmatch '^https://') {
    throw "Privacy, support, and website URLs must use HTTPS."
}
if ([string]::IsNullOrWhiteSpace($submission.certification.server) -or
    [string]::IsNullOrWhiteSpace($submission.certification.token)) {
    throw "Certification server and token are required."
}
if (@($submission.availability.markets).Count -eq 0) {
    throw "At least one market is required."
}
if ($submission.availability.discoverability -notin @(
    "Available in Microsoft Store",
    "Available through link"
)) {
    throw "Submission discoverability is invalid."
}
if ($submission.availability.pricing -notin @("Free", "Paid", "Freemium", "Subscription")) {
    throw "Submission pricing is invalid."
}
if (@($submission.availability.deviceFamily) -notcontains "PC") {
    throw "MSI/EXE Store submissions must target PC devices."
}
if (@($submission.package.supportedLanguages) -notcontains "zh-CN") {
    throw "The package must declare its Simplified Chinese language."
}
if (-not $submission.properties.accessesPersonalInformation) {
    throw "Win32 products must provide a privacy declaration and policy."
}
if (-not $submission.properties.dependsOnNonMicrosoftDriversOrNTServices) {
    throw "The WinFsp driver dependency must be declared."
}
if ([string]::IsNullOrWhiteSpace($submission.properties.category)) {
    throw "A Partner Center category is required."
}
if ($submission.listing.language -ne "zh-CN") {
    throw "The prepared listing language must be zh-CN."
}
if ([string]::IsNullOrWhiteSpace($submission.listing.shortDescription) -or
    $submission.listing.shortDescription.Length -gt 1000) {
    throw "Short description is missing or exceeds 1,000 characters."
}
if ([string]::IsNullOrWhiteSpace($submission.listing.licenseTerms) -or
    $submission.listing.licenseTerms.Length -gt 10000) {
    throw "Applicable license terms are missing or exceed 10,000 characters."
}
if (@($submission.listing.appFeatures).Count -eq 0 -or
    @($submission.listing.appFeatures).Count -gt 20) {
    throw "Store listing must contain between 1 and 20 product features."
}
if (@($submission.listing.keywords).Count -gt 7) {
    throw "Store listing may contain at most seven keywords."
}
if (@($submission.listing.minimumSystemRequirements).Count -eq 0 -or
    @($submission.listing.minimumSystemRequirements).Count -gt 11) {
    throw "Store listing must contain between 1 and 11 minimum system requirements."
}
if (@($submission.listing.screenshots).Count -lt 4 -or
    @($submission.listing.screenshots).Count -gt 10) {
    throw "Store listing should contain between 4 and 10 screenshots."
}

$localMSI = Join-Path $root "dist\store\DeveloperMount-$($submission.version)-x64.msi"
if (Test-Path -LiteralPath $localMSI -PathType Leaf) {
    $localHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $localMSI).Hash
    if (-not $localHash.Equals([string]$submission.package.sha256, [StringComparison]::OrdinalIgnoreCase)) {
        throw "Submission SHA-256 does not match the local MSI."
    }
}

$submissionAssets = @(
    $submission.listing.descriptionSource,
    $submission.listing.logos.boxArt1x1,
    $submission.listing.logos.posterArt2x3,
    $submission.certification.notesSource,
    $submission.certification.ageRatingGuidanceSource
)
$submissionAssets += @($submission.listing.screenshots)
foreach ($asset in $submissionAssets) {
    if ([string]::IsNullOrWhiteSpace($asset)) {
        throw "Partner Center source or asset path is empty."
    }
    $assetPath = Join-Path $root ([string]$asset)
    if (-not (Test-Path -LiteralPath $assetPath -PathType Leaf)) {
        throw "Partner Center source or asset does not exist: $asset"
    }
}

if ($RequireSignature) {
    foreach ($artifact in @(
        $localMSI,
        (Join-Path $root "dist\store-stage\DeveloperMount.exe"),
        (Join-Path $root "dist\store-stage\devmount-winfsp.exe")
    )) {
        if (-not (Test-Path -LiteralPath $artifact -PathType Leaf)) {
            throw "Signature input is missing: $artifact"
        }
        if ((Get-AuthenticodeSignature -LiteralPath $artifact).Status -ne "Valid") {
            throw "Trusted Authenticode signature is required: $artifact"
        }
    }
}

if (-not $SkipNetwork) {
    foreach ($url in @(
        $submission.listing.privacyPolicyUrl,
        $submission.listing.supportUrl,
        $submission.listing.websiteUrl
    )) {
        try {
            $response = Invoke-WebRequest -Uri $url -Method Head -MaximumRedirection 5
            if ($response.StatusCode -lt 200 -or $response.StatusCode -ge 400) {
                throw "HTTP $($response.StatusCode)"
            }
        }
        catch {
            throw "Public URL validation failed for $url`: $($_.Exception.Message)"
        }
    }

    $downloadPath = Join-Path (
        [IO.Path]::GetTempPath()
    ) ("developer-mount-store-validation-" + [guid]::NewGuid().ToString("N") + ".msi")
    try {
        Invoke-WebRequest `
            -Uri $submission.package.url `
            -OutFile $downloadPath `
            -MaximumRedirection 5
        $downloadHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $downloadPath).Hash
        if (-not $downloadHash.Equals(
            [string]$submission.package.sha256,
            [StringComparison]::OrdinalIgnoreCase
        )) {
            throw "Downloaded installer SHA-256 does not match the submission."
        }
        if ($RequireSignature -and
            (Get-AuthenticodeSignature -LiteralPath $downloadPath).Status -ne "Valid") {
            throw "Downloaded installer does not have a trusted Authenticode signature."
        }
    }
    catch {
        throw "Public installer validation failed: $($_.Exception.Message)"
    }
    finally {
        if (Test-Path -LiteralPath $downloadPath -PathType Leaf) {
            Remove-Item -LiteralPath $downloadPath -Force
        }
    }
}

Write-Host "Partner Center submission validation passed for Developer Mount $($submission.version)."
Write-Host "No credentials were printed."
