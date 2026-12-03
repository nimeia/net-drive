param(
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$dist = Join-Path $root "dist"
if ($Version -eq "") {
    $Version = (Get-Content -Raw (Join-Path $root "VERSION")).Trim()
}
if ($Version -notmatch '^\d+\.\d+\.\d+(?:\.\d+)?$') {
    throw "Version must be a three- or four-part numeric version."
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw "Go is not available in PATH. Install Go or add it to PATH before running this script."
}
if (-not (Get-Command npm -ErrorAction SilentlyContinue)) {
    throw "npm is not available in PATH. Install Node.js before building the desktop interface."
}

New-Item -ItemType Directory -Path $dist -Force | Out-Null

$desktopUI = Join-Path $root "desktop-ui"
$frontendSource = Join-Path $desktopUI "dist\client"
$frontendEmbed = Join-Path $root "cmd\devmount-ui\frontend"

Push-Location $desktopUI
try {
    $previousViteVersion = $env:VITE_APP_VERSION
    $env:VITE_APP_VERSION = $Version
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

$targets = @(
    @{ Name = "devmount-server.exe"; Package = "./cmd/devmount-server" },
    @{ Name = "devmount-schedule.exe"; Package = "./cmd/devmount-schedule" },
    @{ Name = "devmount-client.exe"; Package = "./cmd/devmount-client" },
    @{ Name = "devmount-winfsp.exe"; Package = "./cmd/devmount-winfsp" },
    @{ Name = "devmount-client-win32.exe"; Package = "./cmd/devmount-client-win32"; Ldflags = "-H windowsgui" },
    @{ Name = "devmount-support-console.exe"; Package = "./cmd/devmount-support-console"; Ldflags = "-H windowsgui" },
    @{ Name = "DeveloperMount.exe"; Package = "./cmd/devmount-ui"; Desktop = $true }
)

Push-Location $root
try {
    & (Join-Path $scriptDir "generate-windows-resources.ps1") -Version $Version
    $previousCgo = $env:CGO_ENABLED
    $env:CGO_ENABLED = "0"
    foreach ($target in $targets) {
        $output = Join-Path $dist $target.Name
        $versionFlag = "-X developer-mount/internal/buildinfo.Version=$Version"
        if ($target.Desktop) {
            go build -tags "desktop,production" -ldflags "-H windowsgui -s -w $versionFlag" -trimpath -o $output $target.Package
        }
        elseif ($target.Ldflags) {
            go build -ldflags "$($target.Ldflags) -s -w $versionFlag" -trimpath -o $output $target.Package
        }
        else {
            go build -ldflags "-s -w $versionFlag" -trimpath -o $output $target.Package
        }
        if ($LASTEXITCODE -ne 0) {
            throw "go build failed for $($target.Package)"
        }
    }
}
finally {
    $env:CGO_ENABLED = $previousCgo
    Remove-Item -LiteralPath `
        (Join-Path $root "cmd\devmount-ui\rsrc_windows_amd64.syso"),`
        (Join-Path $root "cmd\devmount-winfsp\rsrc_windows_amd64.syso") `
        -Force -ErrorAction SilentlyContinue
    Pop-Location
}

Write-Host "Built Developer Mount $Version binaries into $dist"
