param(
    [string]$Version = "",
    [switch]$RequireSignature,
    [switch]$Launch
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$dist = [IO.Path]::GetFullPath((Join-Path $root "dist"))
if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
}
if ($Version -notmatch '^\d+\.\d+\.\d+$') {
    throw "Sandbox validation requires a three-part version."
}

$msi = [IO.Path]::GetFullPath((Join-Path $dist "store\DeveloperMount-$Version-x64.msi"))
if (-not (Test-Path -LiteralPath $msi -PathType Leaf)) {
    throw "Store MSI does not exist: $msi"
}
$signature = Get-AuthenticodeSignature -LiteralPath $msi
if ($RequireSignature -and $signature.Status -ne "Valid") {
    throw "The final sandbox gate requires a valid trusted MSI signature."
}

$runID = (Get-Date).ToString("yyyyMMdd-HHmmss") + "-" + [guid]::NewGuid().ToString("N").Substring(0, 8)
$bundleDirectory = [IO.Path]::GetFullPath((Join-Path $dist "store-sandbox\$Version-$runID\bundle"))
$resultsDirectory = [IO.Path]::GetFullPath((Join-Path $dist "store-sandbox\$Version-$runID\results"))
foreach ($path in @($bundleDirectory, $resultsDirectory)) {
    if (-not $path.StartsWith(
        $dist + [IO.Path]::DirectorySeparatorChar,
        [StringComparison]::OrdinalIgnoreCase
    )) {
        throw "Refusing to create an unexpected sandbox path: $path"
    }
    New-Item -ItemType Directory -Path $path -Force | Out-Null
}

$msiName = [IO.Path]::GetFileName($msi)
Copy-Item -LiteralPath $msi -Destination (Join-Path $bundleDirectory $msiName) -Force
Copy-Item `
    -LiteralPath (Join-Path $root "tests\windows-sandbox\Run-StoreValidation.ps1") `
    -Destination (Join-Path $bundleDirectory "Run-StoreValidation.ps1") `
    -Force

$validation = [ordered]@{
    Version = $Version
    MSI = $msiName
    SHA256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $msi).Hash.ToLowerInvariant()
    RequireSignature = [bool]$RequireSignature
    CreatedAt = (Get-Date).ToString("o")
}
[IO.File]::WriteAllText(
    (Join-Path $bundleDirectory "validation.json"),
    ($validation | ConvertTo-Json -Depth 4) + "`n",
    [Text.UTF8Encoding]::new($false)
)

$escapedBundle = [Security.SecurityElement]::Escape($bundleDirectory)
$escapedResults = [Security.SecurityElement]::Escape($resultsDirectory)
$configuration = @"
<Configuration>
  <VGpu>Disable</VGpu>
  <Networking>Disable</Networking>
  <ClipboardRedirection>Disable</ClipboardRedirection>
  <PrinterRedirection>Disable</PrinterRedirection>
  <ProtectedClient>Enable</ProtectedClient>
  <MemoryInMB>4096</MemoryInMB>
  <MappedFolders>
    <MappedFolder>
      <HostFolder>$escapedBundle</HostFolder>
      <SandboxFolder>C:\DeveloperMountBundle</SandboxFolder>
      <ReadOnly>true</ReadOnly>
    </MappedFolder>
    <MappedFolder>
      <HostFolder>$escapedResults</HostFolder>
      <SandboxFolder>C:\DeveloperMountResults</SandboxFolder>
      <ReadOnly>false</ReadOnly>
    </MappedFolder>
  </MappedFolders>
  <LogonCommand>
    <Command>powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\DeveloperMountBundle\Run-StoreValidation.ps1</Command>
  </LogonCommand>
</Configuration>
"@
$wsbPath = Join-Path (Split-Path -Parent $bundleDirectory) "DeveloperMount-$Version-offline-validation.wsb"
[IO.File]::WriteAllText($wsbPath, $configuration, [Text.UTF8Encoding]::new($false))

Write-Host "Windows Sandbox validation package created:"
Write-Host "  Configuration: $wsbPath"
Write-Host "  Results folder: $resultsDirectory"
Write-Host "  Network access: disabled"
Write-Host "  Trusted signature required: $([bool]$RequireSignature)"

if ($Launch) {
    $sandbox = Get-Command WindowsSandbox.exe -ErrorAction SilentlyContinue
    if (-not $sandbox) {
        throw "Windows Sandbox is not installed or enabled on this computer."
    }
    Start-Process -FilePath $sandbox.Source -ArgumentList ('"' + $wsbPath + '"')
}
