param(
    [Parameter(Mandatory = $true)][string]$Publisher,
    [Parameter(Mandatory = $true)][string]$InstallerUrl,
    [Parameter(Mandatory = $true)][string]$CertificationServer,
    [Parameter(Mandatory = $true)][string[]]$Markets,
    [string]$CertificationToken = $env:DEVMOUNT_CERTIFICATION_TOKEN,
    [string]$PrivacyPolicyUrl = "https://github.com/nimeia/net-drive/blob/main/docs/store/privacy-policy.zh-CN.md",
    [string]$SupportUrl = "https://github.com/nimeia/net-drive/issues",
    [string]$WebsiteUrl = "https://github.com/nimeia/net-drive",
    [ValidateSet("Available in Microsoft Store", "Available through link")]
    [string]$Discoverability = "Available in Microsoft Store",
    [ValidateSet("Free", "Paid", "Freemium", "Subscription")]
    [string]$Pricing = "Free",
    [string]$Category = "Developer tools",
    [string]$OutputPath = "",
    [switch]$SkipNetwork,
    [switch]$AllowUnsignedEngineeringDraft,
    [switch]$Force
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
$storeDirectory = Join-Path $root "dist\store"
$sourcePath = Join-Path $storeDirectory "DeveloperMount-$version-partner-center.json"
$msiPath = Join-Path $storeDirectory "DeveloperMount-$version-x64.msi"

if ([string]::IsNullOrWhiteSpace($CertificationToken)) {
    throw "Set DEVMOUNT_CERTIFICATION_TOKEN or pass -CertificationToken."
}
if ([string]::IsNullOrWhiteSpace($Publisher)) {
    throw "Publisher must not be empty."
}
if (@($Markets | Where-Object { -not [string]::IsNullOrWhiteSpace($_) }).Count -eq 0) {
    throw "At least one Partner Center market is required."
}
if ([string]::IsNullOrWhiteSpace($Category)) {
    throw "Category must not be empty."
}
if (-not (Test-Path -LiteralPath $sourcePath -PathType Leaf)) {
    throw "Partner Center draft does not exist: $sourcePath"
}
if (-not (Test-Path -LiteralPath $msiPath -PathType Leaf)) {
    throw "Store MSI does not exist: $msiPath"
}
foreach ($url in @($InstallerUrl, $PrivacyPolicyUrl, $SupportUrl, $WebsiteUrl)) {
    if ($url -notmatch '^https://') {
        throw "All public URLs must use HTTPS: $url"
    }
}
if ($CertificationServer -notmatch '^[^:\s]+:\d+$') {
    throw "Certification server must use host:port format."
}

if (-not $AllowUnsignedEngineeringDraft) {
    $signedArtifacts = @(
        $msiPath,
        (Join-Path $root "dist\store-stage\DeveloperMount.exe"),
        (Join-Path $root "dist\store-stage\devmount-winfsp.exe")
    )
    foreach ($artifact in $signedArtifacts) {
        if (-not (Test-Path -LiteralPath $artifact -PathType Leaf)) {
            throw "Final submission signature input is missing: $artifact"
        }
        if ((Get-AuthenticodeSignature -LiteralPath $artifact).Status -ne "Valid") {
            throw "Final submission requires a trusted Authenticode signature: $artifact"
        }
    }
}

if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $OutputPath = Join-Path $storeDirectory "DeveloperMount-$version-partner-center.private.json"
}
$OutputPath = [IO.Path]::GetFullPath($OutputPath)
$distDirectory = [IO.Path]::GetFullPath((Join-Path $root "dist"))
if (-not $OutputPath.StartsWith(
    $distDirectory + [IO.Path]::DirectorySeparatorChar,
    [StringComparison]::OrdinalIgnoreCase
)) {
    throw "The private submission draft must stay under the ignored dist directory."
}
if ((Test-Path -LiteralPath $OutputPath) -and -not $Force) {
    throw "Output already exists. Pass -Force to replace it: $OutputPath"
}

$submission = Get-Content -Raw -LiteralPath $sourcePath | ConvertFrom-Json
$submission.publisher = $Publisher.Trim()
$submission.availability.markets = @(
    $Markets |
        ForEach-Object { $_.Trim() } |
        Where-Object { $_ -ne "" } |
        Select-Object -Unique
)
$submission.availability.discoverability = $Discoverability
$submission.availability.pricing = $Pricing
$submission.properties.category = $Category.Trim()
$submission.package.url = $InstallerUrl.Trim()
$submission.package.sha256 = (
    Get-FileHash -Algorithm SHA256 -LiteralPath $msiPath
).Hash.ToLowerInvariant()
$submission.listing.privacyPolicyUrl = $PrivacyPolicyUrl.Trim()
$submission.listing.supportUrl = $SupportUrl.Trim()
$submission.listing.websiteUrl = $WebsiteUrl.Trim()
$submission.certification.server = $CertificationServer.Trim()
$submission.certification.token = $CertificationToken

[IO.Directory]::CreateDirectory((Split-Path -Parent $OutputPath)) | Out-Null
[IO.File]::WriteAllText(
    $OutputPath,
    ($submission | ConvertTo-Json -Depth 10) + "`n",
    [Text.UTF8Encoding]::new($false)
)

try {
    & (Join-Path $scriptDir "validate-partner-center.ps1") `
        -SubmissionPath $OutputPath `
        -SkipNetwork:$SkipNetwork `
        -RequireSignature:(-not $AllowUnsignedEngineeringDraft)
}
catch {
    throw "Private draft was created but validation failed: $($_.Exception.Message)"
}

Write-Host "Private Partner Center draft created and validated:"
Write-Host "  Path: $OutputPath"
Write-Host "  MSI SHA-256: $($submission.package.sha256)"
Write-Host "The certification token was not printed."
