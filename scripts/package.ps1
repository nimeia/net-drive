$ErrorActionPreference = "Stop"

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$dist = Join-Path $root "dist"
$version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
if ($version -notmatch '^\d+\.\d+\.\d+(?:\.\d+)?$') {
    throw "VERSION must contain a three- or four-part numeric version."
}
$output = if ($args.Count -gt 0) { [IO.Path]::GetFullPath($args[0]) } else { Join-Path $dist "devmount-windows-amd64.zip" }
$distFull = [IO.Path]::GetFullPath($dist) + [IO.Path]::DirectorySeparatorChar

if (-not $output.StartsWith($distFull, [StringComparison]::OrdinalIgnoreCase) -or [IO.Path]::GetExtension($output) -ne ".zip") {
    throw "Output must be a .zip below $dist"
}

$stageRoot = Join-Path ([IO.Path]::GetTempPath()) ("devmount-package-" + [guid]::NewGuid().ToString("N"))
$stage = Join-Path $stageRoot "devmount"
New-Item -ItemType Directory -Path (Join-Path $stage "configs"),(Join-Path $stage "docs") -Force | Out-Null
New-Item -ItemType Directory -Path $dist -Force | Out-Null

$desktopUI = Join-Path $root "desktop-ui"
$frontendSource = Join-Path $desktopUI "dist\client"
$frontendEmbed = Join-Path $root "cmd\devmount-ui\frontend"

if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
    throw "npm is not available in PATH. Install Node.js before packaging the desktop interface."
}

Push-Location $desktopUI
try {
    $previousViteVersion = $env:VITE_APP_VERSION
    $env:VITE_APP_VERSION = $version
    npm run build
    if ($LASTEXITCODE -ne 0) {
        throw "desktop UI build failed"
    }
}
finally {
    $env:VITE_APP_VERSION = $previousViteVersion
    Pop-Location
}

$frontendEmbedFull = [IO.Path]::GetFullPath($frontendEmbed)
$expectedEmbedFull = [IO.Path]::GetFullPath((Join-Path $root "cmd\devmount-ui\frontend"))
if (-not $frontendEmbedFull.Equals($expectedEmbedFull, [StringComparison]::OrdinalIgnoreCase)) {
    throw "Refusing to refresh an unexpected frontend embed path: $frontendEmbedFull"
}
New-Item -ItemType Directory -Path $frontendEmbedFull -Force | Out-Null
Get-ChildItem -LiteralPath $frontendEmbedFull -Force | Remove-Item -Recurse -Force
Copy-Item -Path (Join-Path $frontendSource "*") -Destination $frontendEmbedFull -Recurse -Force

Push-Location $root
try {
    & (Join-Path $scriptDir "collect-third-party-licenses.ps1")
    & (Join-Path $scriptDir "generate-windows-resources.ps1") -Version $version
    $previousCgo = $env:CGO_ENABLED
    $previousGoos = $env:GOOS
    $previousGoarch = $env:GOARCH
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $targets = @(
        @{ Name = "devmount-server.exe"; Package = "./cmd/devmount-server" },
        @{ Name = "devmount-client.exe"; Package = "./cmd/devmount-client" },
        @{ Name = "devmount-winfsp.exe"; Package = "./cmd/devmount-winfsp" },
        @{ Name = "DeveloperMount.exe"; Package = "./cmd/devmount-ui"; Desktop = $true }
    )
    foreach ($target in $targets) {
        $versionFlag = "-X developer-mount/internal/buildinfo.Version=$version"
        if ($target.Desktop) {
            go build -tags "desktop,production" -ldflags "-H windowsgui -s -w $versionFlag" -trimpath -o (Join-Path $stage $target.Name) $target.Package
        }
        else {
            go build -ldflags "-s -w $versionFlag" -trimpath -o (Join-Path $stage $target.Name) $target.Package
        }
        if ($LASTEXITCODE -ne 0) {
            throw "go build failed for $($target.Package)"
        }
    }
    Copy-Item -LiteralPath "README.md","Task.md" -Destination $stage
    Copy-Item -LiteralPath "THIRD-PARTY-NOTICES.md","THIRD-PARTY-LICENSES.txt" -Destination $stage
    Copy-Item -LiteralPath "configs\devmount.example.json" -Destination (Join-Path $stage "configs")
    Copy-Item -LiteralPath "docs\architecture\windows-winfsp-callback-host.md" -Destination (Join-Path $stage "docs")
    Copy-Item -LiteralPath "third_party\cgofuse\LICENSE.txt" -Destination (Join-Path $stage "CGOFUSE-LICENSE.txt")
    Copy-Item -LiteralPath "third_party\cgofuse\NOTICE.md" -Destination (Join-Path $stage "CGOFUSE-NOTICE.md")
    if (Test-Path -LiteralPath $output) {
        Remove-Item -LiteralPath $output -Force
    }
    Compress-Archive -LiteralPath $stage -DestinationPath $output -CompressionLevel Optimal
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $output).Hash.ToLowerInvariant()
    [IO.File]::WriteAllText($output + ".sha256", "$hash  $([IO.Path]::GetFileName($output))`n", [Text.UTF8Encoding]::new($false))
}
finally {
    $env:CGO_ENABLED = $previousCgo
    $env:GOOS = $previousGoos
    $env:GOARCH = $previousGoarch
    Remove-Item -LiteralPath `
        (Join-Path $root "cmd\devmount-ui\rsrc_windows_amd64.syso"),`
        (Join-Path $root "cmd\devmount-winfsp\rsrc_windows_amd64.syso") `
        -Force -ErrorAction SilentlyContinue
    Pop-Location
    $stageRootFull = [IO.Path]::GetFullPath($stageRoot)
    $tempFull = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
    if ($stageRootFull.StartsWith($tempFull, [StringComparison]::OrdinalIgnoreCase) -and (Test-Path -LiteralPath $stageRootFull)) {
        Remove-Item -LiteralPath $stageRootFull -Recurse -Force
    }
}

Write-Host "Packaged release to $output"
