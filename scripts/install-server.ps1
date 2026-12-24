param(
    [string]$Layout = "",
    [string]$Addr = "127.0.0.1:17890",
    [string]$StatusAddr = "127.0.0.1:17891",
    [string]$Root = ".",
    [switch]$Build,
    [switch]$SkipBuild,
    [switch]$Start,
    [switch]$SkipStart
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
if (-not $Layout) {
    $Layout = Join-Path $RepoRoot "dist\server-install"
}
New-Item -ItemType Directory -Force -Path $Layout | Out-Null
$Workspace = (Resolve-Path $Root).Path

$Token = -join ((1..32) | ForEach-Object { "{0:x}" -f (Get-Random -Maximum 16) })
if ($Token.Length -lt 16) {
    $Token = [guid]::NewGuid().ToString("N") + [guid]::NewGuid().ToString("N")
}

$BinName = "devmount-server.exe"
$BinPath = Join-Path $Layout $BinName
$NeedBuild = -not $SkipBuild
if ($NeedBuild) {
    Push-Location $RepoRoot
    try {
        go build -trimpath -o $BinPath ./cmd/devmount-server
        if ($LASTEXITCODE -ne 0) { throw "go build failed" }
    } finally {
        Pop-Location
    }
}

$ConfigPath = Join-Path $Layout "devmount.json"
$TokenPath = Join-Path $Layout "token.txt"
$AuditPath = Join-Path $Layout "devmount-audit.jsonl"
$Config = [ordered]@{
    addr             = $Addr
    root_path        = $Workspace
    auth_token       = $Token
    journal_retention = 256
    status_addr      = $StatusAddr
    audit_log_path   = $AuditPath
    watch_enabled    = $true
    watch_interval_ms = 1000
    watch_max_entries = 50000
    max_connections  = 256
}
$Config | ConvertTo-Json | Set-Content -Path $ConfigPath -Encoding utf8
Set-Content -Path $TokenPath -Value $Token -Encoding ascii

$HealthUrl = "http://$StatusAddr/healthz"
$InstallNotes = @"
Developer Mount server layout
address: $Addr
token: $Token
health_url: $HealthUrl
status_url: http://$StatusAddr/status
config: $ConfigPath
binary: $BinPath
workspace: $Workspace

Start:
  $BinPath -config $ConfigPath -view log

Windows service (nssm example):
  nssm install DeveloperMountServer `"$BinPath`" -config `"$ConfigPath`" -view log

Linux systemd notes:
  copy the binary to /usr/local/bin/devmount-server
  copy the config to /etc/devmount/devmount.json
  open $Addr in the firewall if clients are remote
"@
Set-Content -Path (Join-Path $Layout "INSTALL.txt") -Value $InstallNotes -Encoding utf8

Write-Output "address=$Addr"
Write-Output "token=$Token"
Write-Output "health_url=$HealthUrl"
Write-Output "layout=$Layout"

$ShouldStart = $Start -and -not $SkipStart
if ($ShouldStart) {
    & $BinPath -config $ConfigPath -view log
}
