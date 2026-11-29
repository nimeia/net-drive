param(
    [string]$Version = "",
    [switch]$RequireSignature
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
}
if ($Version -notmatch '^\d+\.\d+\.\d+(?:\.\d+)?$') {
    throw "Version must be a three- or four-part numeric version."
}

function Assert-True {
    param([bool]$Condition, [string]$Message)
    if (-not $Condition) {
        throw $Message
    }
}

function Test-PESecurity {
    param([Parameter(Mandatory = $true)][string]$Path)

    $stream = [IO.File]::OpenRead($Path)
    $reader = [IO.BinaryReader]::new($stream)
    try {
        Assert-True ($stream.Length -ge 512) "$Path is too small to be a PE file."
        $stream.Position = 0x3c
        $peOffset = $reader.ReadUInt32()
        Assert-True ($peOffset -lt ($stream.Length - 256)) "$Path has an invalid PE header offset."
        $stream.Position = $peOffset
        Assert-True ($reader.ReadUInt32() -eq 0x00004550) "$Path is missing the PE signature."
        Assert-True ($reader.ReadUInt16() -eq 0x8664) "$Path is not an AMD64 executable."
        $sectionCount = $reader.ReadUInt16()
        $stream.Position += 12
        $optionalHeaderSize = $reader.ReadUInt16()
        $stream.Position += 2
        $optionalHeaderStart = $stream.Position
        Assert-True ($reader.ReadUInt16() -eq 0x20b) "$Path is not a PE32+ executable."

        $stream.Position = $optionalHeaderStart + 70
        $dllCharacteristics = $reader.ReadUInt16()
        Assert-True (($dllCharacteristics -band 0x0020) -ne 0) "$Path does not enable high-entropy ASLR."
        Assert-True (($dllCharacteristics -band 0x0040) -ne 0) "$Path does not enable ASLR."
        Assert-True (($dllCharacteristics -band 0x0100) -ne 0) "$Path does not enable DEP/NX."

        $sectionStart = $optionalHeaderStart + $optionalHeaderSize
        for ($index = 0; $index -lt $sectionCount; $index++) {
            $stream.Position = $sectionStart + ($index * 40)
            $nameBytes = $reader.ReadBytes(8)
            $name = ([Text.Encoding]::ASCII.GetString($nameBytes)).Trim([char]0)
            $stream.Position += 28
            $characteristics = $reader.ReadUInt32()
            $isExecutable = ($characteristics -band 0x20000000) -ne 0
            $isWritable = ($characteristics -band 0x80000000) -ne 0
            Assert-True (-not ($isExecutable -and $isWritable)) "$Path contains a writable executable section: $name"
        }
    }
    finally {
        $reader.Dispose()
        $stream.Dispose()
    }
}

$storeDirectory = Join-Path $root "dist\store"
$stageDirectory = Join-Path $root "dist\store-stage"
$msi = Join-Path $storeDirectory "DeveloperMount-$Version-x64.msi"
$hashFile = $msi + ".sha256"
$releaseManifestPath = Join-Path $storeDirectory "DeveloperMount-$Version-x64.release.json"
$partnerCenterSubmissionPath = Join-Path $storeDirectory "DeveloperMount-$Version-partner-center.json"
$mainExecutable = Join-Path $stageDirectory "DeveloperMount.exe"
$mountExecutable = Join-Path $stageDirectory "devmount-winfsp.exe"
$thirdPartyLicenses = Join-Path $root "THIRD-PARTY-LICENSES.txt"

foreach ($path in @($msi, $hashFile, $releaseManifestPath, $partnerCenterSubmissionPath, $mainExecutable, $mountExecutable, $thirdPartyLicenses)) {
    Assert-True (Test-Path -LiteralPath $path -PathType Leaf) "Missing Store artifact: $path"
}
Assert-True ((Get-Item -LiteralPath $thirdPartyLicenses).Length -gt 10000) "Third-party license bundle is unexpectedly small."

$expectedFourPartVersion = (@($Version.Split('.')) + @("0", "0", "0", "0"))[0..3] -join "."
foreach ($path in @($mainExecutable, $mountExecutable)) {
    $info = (Get-Item -LiteralPath $path).VersionInfo
    Assert-True ($info.ProductName -eq "Developer Mount") "$path has an unexpected product name."
    Assert-True ($info.ProductVersion -eq $expectedFourPartVersion) "$path has product version $($info.ProductVersion), expected $expectedFourPartVersion."
    Assert-True ($info.FileVersion -eq $expectedFourPartVersion) "$path has file version $($info.FileVersion), expected $expectedFourPartVersion."
    Test-PESecurity -Path $path
    if ($RequireSignature) {
        $signature = Get-AuthenticodeSignature -LiteralPath $path
        Assert-True ($signature.Status -eq "Valid") "$path does not have a valid Authenticode signature."
    }
}

$actualHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $msi).Hash.ToLowerInvariant()
$hashLine = (Get-Content -Raw -LiteralPath $hashFile).Trim()
Assert-True ($hashLine -eq "$actualHash  $([IO.Path]::GetFileName($msi))") "MSI SHA-256 sidecar does not match the MSI."

$releaseManifest = Get-Content -Raw -LiteralPath $releaseManifestPath | ConvertFrom-Json
Assert-True ($releaseManifest.version -eq $Version) "Release manifest version does not match."
Assert-True ($releaseManifest.architecture -eq "x64") "Release manifest architecture is not x64."
Assert-True ($releaseManifest.sha256 -eq $actualHash) "Release manifest SHA-256 does not match the MSI."
Assert-True (-not $releaseManifest.winFspBundled) "Release manifest unexpectedly claims WinFsp is bundled."
Assert-True (-not $releaseManifest.webView2Bundled) "Release manifest unexpectedly claims WebView2 is bundled."
$partnerCenterSubmission = Get-Content -Raw -LiteralPath $partnerCenterSubmissionPath | ConvertFrom-Json
Assert-True ($partnerCenterSubmission.version -eq $Version) "Partner Center draft version does not match."
Assert-True ($partnerCenterSubmission.package.sha256 -eq $actualHash) "Partner Center draft SHA-256 does not match the MSI."
Assert-True ($partnerCenterSubmission.package.silentInstallParameters -eq "/qn /norestart") "Partner Center silent install parameters are incorrect."
Assert-True ($partnerCenterSubmission.listing.screenshots.Count -eq 5) "Partner Center draft does not list all screenshots."
Assert-True ($partnerCenterSubmission.listing.appFeatures.Count -ge 4) "Partner Center draft needs at least four product features."
Assert-True ($partnerCenterSubmission.listing.keywords.Count -le 7) "Partner Center draft contains too many keywords."
Assert-True (-not [string]::IsNullOrWhiteSpace($partnerCenterSubmission.listing.licenseTerms)) "Partner Center license terms are missing."
Assert-True ($partnerCenterSubmission.properties.accessesPersonalInformation) "Win32 privacy declaration must be enabled."
Assert-True ($partnerCenterSubmission.properties.dependsOnNonMicrosoftDriversOrNTServices) "WinFsp dependency declaration must be enabled."

$windowsInstaller = New-Object -ComObject WindowsInstaller.Installer
$msiDatabase = $windowsInstaller.OpenDatabase($msi, 0)
function Read-MSIProperty {
    param([Parameter(Mandatory = $true)][string]$Name)
    $view = $msiDatabase.OpenView("SELECT ``Value`` FROM ``Property`` WHERE ``Property``='$Name'")
    try {
        [void]$view.Execute()
        $record = $view.Fetch()
        if ($record) {
            return $record.StringData(1)
        }
        return ""
    }
    finally {
        [void]$view.Close()
    }
}
Assert-True ((Read-MSIProperty -Name "ProductName") -eq "Developer Mount") "MSI product name is incorrect."
Assert-True ((Read-MSIProperty -Name "ProductVersion") -eq $Version) "MSI product version is incorrect."
Assert-True ((Read-MSIProperty -Name "Manufacturer") -eq $releaseManifest.publisher) "MSI manufacturer does not match the release manifest."
Assert-True ((Read-MSIProperty -Name "UpgradeCode") -eq "{F8D61816-4D3E-4EB8-B641-433450510F0D}") "MSI UpgradeCode is incorrect."
$msiSummary = $msiDatabase.SummaryInformation(0)
Assert-True ($msiSummary.Property(7) -eq "x64;2052") "MSI summary template is not x64 Simplified Chinese."
Assert-True ($msiSummary.Property(1) -eq 936) "MSI database code page is not Simplified Chinese (936)."

if ($RequireSignature) {
    $msiSignature = Get-AuthenticodeSignature -LiteralPath $msi
    Assert-True ($msiSignature.Status -eq "Valid") "MSI does not have a valid Authenticode signature."
}

Add-Type -AssemblyName System.Drawing
$expectedImages = [ordered]@{
    (Join-Path $root "assets\branding\store\app-icon-512.png") = @(512, 512)
    (Join-Path $root "assets\branding\store\app-tile-300.png") = @(300, 300)
    (Join-Path $root "assets\branding\store\poster-1440x2160.png") = @(1440, 2160)
    (Join-Path $root "assets\branding\store\hero-1920x1080.png") = @(1920, 1080)
}
foreach ($entry in $expectedImages.GetEnumerator()) {
    Assert-True (Test-Path -LiteralPath $entry.Key -PathType Leaf) "Missing Store image: $($entry.Key)"
    $image = [Drawing.Image]::FromFile($entry.Key)
    try {
        Assert-True ($image.Width -eq $entry.Value[0] -and $image.Height -eq $entry.Value[1]) "Unexpected dimensions for $($entry.Key)."
    }
    finally {
        $image.Dispose()
    }
}

$screenshots = @(Get-ChildItem (Join-Path $root "assets\branding\store\screenshots") -File -Filter "*.png")
Assert-True ($screenshots.Count -ge 4) "At least four Store screenshots are required."
foreach ($file in $screenshots) {
    $image = [Drawing.Image]::FromFile($file.FullName)
    try {
        Assert-True ($image.Width -ge 1366 -and $image.Height -ge 768) "$($file.Name) is smaller than 1366 x 768."
    }
    finally {
        $image.Dispose()
    }
}

Write-Host "Store artifact validation passed for Developer Mount $Version."
Write-Host "  MSI SHA-256: $actualHash"
Write-Host "  Screenshots: $($screenshots.Count)"
