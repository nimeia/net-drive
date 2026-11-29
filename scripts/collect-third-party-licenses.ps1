param(
    [string]$OutputPath = ""
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $OutputPath = Join-Path $root "THIRD-PARTY-LICENSES.txt"
}
$OutputPath = [IO.Path]::GetFullPath($OutputPath)

function Find-LicenseFiles {
    param([Parameter(Mandatory = $true)][string]$Directory)
    if (-not (Test-Path -LiteralPath $Directory -PathType Container)) {
        return @()
    }
    return @(
        Get-ChildItem -LiteralPath $Directory -File |
            Where-Object { $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE)([-._].*)?$' } |
            Sort-Object Name
    )
}

$entries = @()
$goRoot = (go env GOROOT).Trim()
if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($goRoot)) {
    throw "Unable to locate GOROOT."
}
$goLicense = Join-Path $goRoot "LICENSE"
if (-not (Test-Path -LiteralPath $goLicense -PathType Leaf)) {
    throw "Go license file was not found: $goLicense"
}
$entries += [ordered]@{
    Name = "Go standard library and runtime"
    Version = (go version)
    Files = @((Get-Item -LiteralPath $goLicense))
}

Push-Location $root
try {
    $moduleLines = @(
        go list -deps `
            -tags "desktop,production" `
            -f '{{with .Module}}{{if .Dir}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' `
            ./cmd/devmount-ui ./cmd/devmount-winfsp |
            Where-Object { -not [string]::IsNullOrWhiteSpace($_) } |
            Sort-Object -Unique
    )
    if ($LASTEXITCODE -ne 0) {
        throw "go list failed while collecting runtime dependencies."
    }
}
finally {
    Pop-Location
}

foreach ($line in $moduleLines) {
    $parts = $line -split '\|', 3
    if ($parts.Count -ne 3 -or $parts[0] -eq "developer-mount") {
        continue
    }
    $licenseFiles = @(Find-LicenseFiles -Directory $parts[2])
    if ($licenseFiles.Count -eq 0) {
        throw "No license or notice file was found for Go module $($parts[0]) in $($parts[2])."
    }
    $entries += [ordered]@{
        Name = $parts[0]
        Version = $parts[1]
        Files = $licenseFiles
    }
}

$frontendDirectory = Join-Path $root "desktop-ui"
$frontendPackage = Get-Content -Raw (Join-Path $frontendDirectory "package.json") | ConvertFrom-Json
$pendingPackages = [Collections.Generic.Queue[string]]::new()
foreach ($name in @($frontendPackage.dependencies.PSObject.Properties.Name | Sort-Object)) {
    $pendingPackages.Enqueue($name)
}
$seenPackages = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
while ($pendingPackages.Count -gt 0) {
    $name = $pendingPackages.Dequeue()
    if (-not $seenPackages.Add($name)) {
        continue
    }
    $packageDirectory = Join-Path $frontendDirectory ("node_modules\" + $name.Replace("/", "\"))
    $packageJSONPath = Join-Path $packageDirectory "package.json"
    if (-not (Test-Path -LiteralPath $packageJSONPath -PathType Leaf)) {
        throw "Frontend dependency is not installed: $name. Run npm ci first."
    }
    $packageJSON = Get-Content -Raw -LiteralPath $packageJSONPath | ConvertFrom-Json
    $licenseFiles = @(Find-LicenseFiles -Directory $packageDirectory)
    if ($licenseFiles.Count -eq 0) {
        throw "No license or notice file was found for frontend package $name."
    }
    $entries += [ordered]@{
        Name = "npm:$name"
        Version = [string]$packageJSON.version
        Files = $licenseFiles
    }
    if ($packageJSON.dependencies) {
        foreach ($dependency in @($packageJSON.dependencies.PSObject.Properties.Name | Sort-Object)) {
            $pendingPackages.Enqueue($dependency)
        }
    }
}

$builder = [Text.StringBuilder]::new()
[void]$builder.AppendLine("DEVELOPER MOUNT THIRD-PARTY LICENSES")
[void]$builder.AppendLine("====================================")
[void]$builder.AppendLine()
[void]$builder.AppendLine("This file contains license and notice texts for third-party software")
[void]$builder.AppendLine("included in the Developer Mount Windows release.")
[void]$builder.AppendLine()

foreach ($entry in @($entries | Sort-Object { $_["Name"] }, { $_["Version"] })) {
    [void]$builder.AppendLine(("=" * 78))
    [void]$builder.AppendLine("Package: $($entry.Name)")
    if (-not [string]::IsNullOrWhiteSpace($entry.Version)) {
        [void]$builder.AppendLine("Version: $($entry.Version)")
    }
    [void]$builder.AppendLine(("=" * 78))
    foreach ($file in $entry.Files) {
        [void]$builder.AppendLine()
        [void]$builder.AppendLine("--- $($file.Name) ---")
        [void]$builder.AppendLine()
        [void]$builder.AppendLine((Get-Content -Raw -LiteralPath $file.FullName).Trim())
    }
    [void]$builder.AppendLine()
}

[IO.File]::WriteAllText(
    $OutputPath,
    $builder.ToString().Replace("`r`n", "`n"),
    [Text.UTF8Encoding]::new($false)
)
Write-Host "Collected $($entries.Count) third-party license entries into $OutputPath"
