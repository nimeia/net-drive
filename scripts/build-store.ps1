param(
    [string]$Version = "",
    [string]$Publisher = "nimeia",
    [string]$CertificateThumbprint = "",
    [string]$PfxPath = "",
    [string]$PfxPassword = "",
    [string]$TimestampUrl = "http://timestamp.digicert.com",
    [switch]$RequireSignature,
    [switch]$SkipTests
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$dist = Join-Path $root "dist"
$stage = Join-Path $dist "store-stage"
$storeOutput = Join-Path $dist "store"

if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
}
if ($Version -notmatch '^\d+\.\d+\.\d+$') {
    throw "Store MSI version must be a three-part numeric version."
}
if ([string]::IsNullOrWhiteSpace($Publisher)) {
    throw "Publisher must not be empty."
}
if (-not (Get-Command dotnet -ErrorAction SilentlyContinue)) {
    throw "dotnet is not available in PATH. Install the .NET SDK before building the MSI."
}

if (-not $SkipTests) {
    Push-Location $root
    try {
        go test ./...
        if ($LASTEXITCODE -ne 0) { throw "Go tests failed." }
        go vet ./...
        if ($LASTEXITCODE -ne 0) { throw "Go vet failed." }
        go run golang.org/x/vuln/cmd/govulncheck@v1.6.0 ./...
        if ($LASTEXITCODE -ne 0) { throw "Go vulnerability scan failed." }
    }
    finally {
        Pop-Location
    }

    Push-Location (Join-Path $root "desktop-ui")
    try {
        npm audit --omit=dev --audit-level=high --registry=https://registry.npmjs.org
        if ($LASTEXITCODE -ne 0) { throw "Desktop UI dependency audit failed." }
        npm run test:sites
        if ($LASTEXITCODE -ne 0) { throw "Desktop UI tests failed." }
    }
    finally {
        Pop-Location
    }
}

& (Join-Path $scriptDir "build.ps1") -Version $Version

$stageFull = [IO.Path]::GetFullPath($stage)
$expectedStageFull = [IO.Path]::GetFullPath((Join-Path $root "dist\store-stage"))
if (-not $stageFull.Equals($expectedStageFull, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to refresh an unexpected Store stage path: $stageFull"
}
if (Test-Path -LiteralPath $stageFull) {
    Remove-Item -LiteralPath $stageFull -Recurse -Force
}
New-Item -ItemType Directory -Path $stageFull -Force | Out-Null

$stagedBinaries = @(
    (Join-Path $stageFull "DeveloperMount.exe"),
    (Join-Path $stageFull "devmount-winfsp.exe")
)
Copy-Item -LiteralPath `
    (Join-Path $dist "DeveloperMount.exe"),`
    (Join-Path $dist "devmount-winfsp.exe") `
    -Destination $stageFull -Force

$signParameters = @{
    Files                 = $stagedBinaries
    CertificateThumbprint = $CertificateThumbprint
    PfxPath               = $PfxPath
    PfxPassword           = $PfxPassword
    TimestampUrl          = $TimestampUrl
    RequireSignature      = $RequireSignature
}
& (Join-Path $scriptDir "sign-windows.ps1") @signParameters

& (Join-Path $scriptDir "collect-third-party-licenses.ps1")

$wixProject = Join-Path $root "installer\DeveloperMount.wixproj"
dotnet build $wixProject -c Release --disable-build-servers `
    "-p:ProductVersion=$Version" `
    "-p:Publisher=$Publisher" `
    "-p:SourceRoot=$root" `
    "-p:BinDir=$stageFull"
if ($LASTEXITCODE -ne 0) {
    throw "WiX MSI build failed."
}

$msi = Join-Path $storeOutput "DeveloperMount-$Version-x64.msi"
if (-not (Test-Path -LiteralPath $msi -PathType Leaf)) {
    throw "Expected MSI was not produced: $msi"
}

$signParameters.Files = @($msi)
& (Join-Path $scriptDir "sign-windows.ps1") @signParameters

$hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $msi).Hash.ToLowerInvariant()
$hashFile = $msi + ".sha256"
[IO.File]::WriteAllText(
    $hashFile,
    "$hash  $([IO.Path]::GetFileName($msi))`n",
    [Text.UTF8Encoding]::new($false)
)

$artifactSignatures = @()
foreach ($file in @($stagedBinaries + $msi)) {
    $signature = Get-AuthenticodeSignature -LiteralPath $file
    $artifactSignatures += [ordered]@{
        file = [IO.Path]::GetFileName($file)
        status = $signature.Status.ToString()
        signer = if ($signature.SignerCertificate) { $signature.SignerCertificate.Subject } else { "" }
    }
}
$releaseManifest = [ordered]@{
    product = "Developer Mount"
    version = $Version
    architecture = "x64"
    publisher = $Publisher
    installer = [IO.Path]::GetFileName($msi)
    sha256 = $hash
    winFspBundled = $false
    webView2Bundled = $false
    signatures = $artifactSignatures
}
$manifestPath = Join-Path $storeOutput "DeveloperMount-$Version-x64.release.json"
[IO.File]::WriteAllText(
    $manifestPath,
    ($releaseManifest | ConvertTo-Json -Depth 5) + "`n",
    [Text.UTF8Encoding]::new($false)
)

$partnerCenterSubmission = [ordered]@{
    productName = "Developer Mount"
    publisher = $Publisher
    version = $Version
    availability = [ordered]@{
        markets = @("PUBLISHER_MARKETS")
        discoverability = "Available in Microsoft Store"
        pricing = "Free"
        freeTrial = "Not applicable"
        deviceFamily = @("PC")
    }
    package = [ordered]@{
        type = "MSI"
        architecture = "x64"
        url = "https://DOWNLOAD_HOST/developer-mount/$Version/$([IO.Path]::GetFileName($msi))"
        silentInstallParameters = "/qn /norestart"
        supportedLanguages = @("zh-CN")
        sha256 = $hash
    }
    dependencies = @(
        "Microsoft Edge WebView2 Runtime",
        "WinFsp 2.1 or later",
        "A reachable Developer Mount server and valid token"
    )
    properties = [ordered]@{
        category = "Developer tools"
        accessesPersonalInformation = $true
        dependsOnNonMicrosoftDriversOrNTServices = $true
        accessibilityTested = $false
        penAndInkSupported = $false
    }
    listing = [ordered]@{
        language = "zh-CN"
        descriptionSource = "docs/store/store-listing.zh-CN.md"
        shortDescription = "将远程开发工作区安全挂载为 Windows 盘符，在资源管理器和常用编辑器中直接浏览、编辑并恢复连接。"
        whatsNew = ""
        appFeatures = @(
            "将远程工作区挂载为 Windows 盘符",
            "支持浏览、保存、目录操作和工作区监控",
            "TLS 1.2+ 与令牌认证",
            "连接、WinFsp、身份和盘符环境检查",
            "自动重连与会话恢复",
            "不含认证令牌的诊断导出",
            "只读挂载选项"
        )
        minimumSystemRequirements = @(
            "Windows 10 22H2（内部版本 19045）或 Windows 11",
            "x64 处理器",
            "Microsoft Edge WebView2 Runtime",
            "WinFsp 2.1 或更高版本",
            "可访问的 Developer Mount 服务器、网络连接和有效认证令牌"
        )
        keywords = @(
            "远程开发",
            "远程工作区",
            "文件系统",
            "网络驱动器",
            "盘符挂载",
            "开发工具",
            "WinFsp"
        )
        privacyPolicyUrl = "https://github.com/nimeia/net-drive/blob/main/docs/store/privacy-policy.zh-CN.md"
        supportUrl = "https://github.com/nimeia/net-drive/issues"
        websiteUrl = "https://github.com/nimeia/net-drive"
        copyright = "Copyright © 2026 nimeia"
        licenseTerms = "Microsoft Standard Application License Terms"
        logos = [ordered]@{
            boxArt1x1 = "assets/branding/store/app-tile-300.png"
            posterArt2x3 = "assets/branding/store/poster-1440x2160.png"
        }
        screenshots = @(
            "assets/branding/store/screenshots/01-workspace-overview-1600x900.png",
            "assets/branding/store/screenshots/02-activity-history-1600x900.png",
            "assets/branding/store/screenshots/03-system-health-1600x900.png",
            "assets/branding/store/screenshots/04-security-settings-1600x900.png",
            "assets/branding/store/screenshots/05-guided-connection-1600x900.png"
        )
    }
    certification = [ordered]@{
        notesSource = "docs/store/certification-notes.md"
        ageRatingGuidanceSource = "docs/store/partner-center-field-map.zh-CN.md"
        server = "CERTIFICATION_SERVER_HOST:PORT"
        workspace = "/certification"
        token = "CERTIFICATION_TOKEN"
    }
}
$submissionPath = Join-Path $storeOutput "DeveloperMount-$Version-partner-center.json"
[IO.File]::WriteAllText(
    $submissionPath,
    ($partnerCenterSubmission | ConvertTo-Json -Depth 7) + "`n",
    [Text.UTF8Encoding]::new($false)
)

if ($RequireSignature) {
    foreach ($file in @($stagedBinaries + $msi)) {
        if ((Get-AuthenticodeSignature -LiteralPath $file).Status -ne "Valid") {
            throw "Store release contains an invalid signature: $file"
        }
    }
}

& (Join-Path $scriptDir "test-store-artifacts.ps1") `
    -Version $Version `
    -RequireSignature:$RequireSignature

Write-Host "Store release ready:"
Write-Host "  MSI: $msi"
Write-Host "  SHA-256: $hash"
Write-Host "  Manifest: $manifestPath"
Write-Host "  Partner Center draft: $submissionPath"
