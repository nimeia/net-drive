param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^\d+\.\d+\.\d+(?:\.\d+)?$')]
    [string]$Version
)

$ErrorActionPreference = "Stop"
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$icon = Join-Path $root "assets\branding\DeveloperMount.ico"
$manifest = Join-Path $root "build\windows\DeveloperMount.manifest"

if (-not (Test-Path -LiteralPath $icon)) {
    & (Join-Path $scriptDir "generate-brand-assets.ps1")
}

$rc = Get-ChildItem "C:\Program Files (x86)\Windows Kits\10\bin" -Recurse -File -Filter rc.exe |
    Where-Object { $_.FullName -match '\\x64\\rc\.exe$' } |
    Sort-Object FullName -Descending |
    Select-Object -First 1
$cvtres = Get-Command llvm-cvtres.exe -ErrorAction SilentlyContinue
if (-not $cvtres) {
    $cvtres = Get-ChildItem @(
        "C:\Program Files\LLVM",
        (Join-Path $env:LOCALAPPDATA "Programs\Swift")
    ) -Recurse -File -Filter llvm-cvtres.exe -ErrorAction SilentlyContinue |
        Sort-Object FullName -Descending |
        Select-Object -First 1
}

if (-not $rc -or -not $cvtres) {
    throw "Windows SDK rc.exe and LLVM llvm-cvtres.exe are required to generate Windows resources."
}
$cvtresPath = if ($cvtres.Source) { $cvtres.Source } else { $cvtres.FullName }

$parts = @($Version.Split('.') | ForEach-Object { [int]$_ })
while ($parts.Count -lt 4) { $parts += 0 }
$numericComma = ($parts[0..3] -join ',')
$numericDot = ($parts[0..3] -join '.')

$targets = @(
    @{ Directory = "cmd\devmount-ui"; OriginalName = "DeveloperMount.exe"; Description = "Developer Mount desktop client"; Icon = $true },
    @{ Directory = "cmd\devmount-winfsp"; OriginalName = "devmount-winfsp.exe"; Description = "Developer Mount WinFsp host"; Icon = $false }
)

foreach ($target in $targets) {
    $targetDirectory = Join-Path $root $target.Directory
    $rcPath = Join-Path $targetDirectory "resource_windows_amd64.rc"
    $resPath = Join-Path $targetDirectory "resource_windows_amd64.res"
    $sysoPath = Join-Path $targetDirectory "rsrc_windows_amd64.syso"
    $iconLine = if ($target.Icon) { "1 ICON `"$($icon.Replace('\','\\'))`"" } else { "" }
    $resourceText = @"
$iconLine
1 24 "$($manifest.Replace('\','\\'))"
1 VERSIONINFO
 FILEVERSION $numericComma
 PRODUCTVERSION $numericComma
 FILEFLAGSMASK 0x3fL
 FILEFLAGS 0x0L
 FILEOS 0x40004L
 FILETYPE 0x1L
 FILESUBTYPE 0x0L
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "080404b0"
    BEGIN
      VALUE "CompanyName", "nimeia\0"
      VALUE "FileDescription", "$($target.Description)\0"
      VALUE "FileVersion", "$numericDot\0"
      VALUE "InternalName", "$($target.OriginalName)\0"
      VALUE "LegalCopyright", "Copyright (c) 2026 nimeia\0"
      VALUE "OriginalFilename", "$($target.OriginalName)\0"
      VALUE "ProductName", "Developer Mount\0"
      VALUE "ProductVersion", "$numericDot\0"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x0804, 1200
  END
END
"@
    [IO.File]::WriteAllText($rcPath, $resourceText, [Text.UTF8Encoding]::new($false))
    try {
        & $rc.FullName /nologo /fo $resPath $rcPath
        if ($LASTEXITCODE -ne 0) { throw "rc.exe failed for $($target.Directory)" }
        & $cvtresPath /NOLOGO /MACHINE:X64 /TIMESTAMP:0 /OUT:$sysoPath $resPath
        if ($LASTEXITCODE -ne 0) { throw "llvm-cvtres.exe failed for $($target.Directory)" }
    }
    finally {
        Remove-Item -LiteralPath $rcPath,$resPath -Force -ErrorAction SilentlyContinue
    }
}

Write-Host "Generated Windows resources for Developer Mount $Version"
