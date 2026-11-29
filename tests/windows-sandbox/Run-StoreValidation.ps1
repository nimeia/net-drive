$ErrorActionPreference = "Stop"

$bundleDirectory = Split-Path -Parent $MyInvocation.MyCommand.Path
$configPath = Join-Path $bundleDirectory "validation.json"
$resultsDirectory = "C:\DeveloperMountResults"
$resultPath = Join-Path $resultsDirectory "result.json"
$installLog = Join-Path $resultsDirectory "install.log"
$uninstallLog = Join-Path $resultsDirectory "uninstall.log"
New-Item -ItemType Directory -Path $resultsDirectory -Force | Out-Null

$config = Get-Content -Raw -LiteralPath $configPath | ConvertFrom-Json
$msi = Join-Path $bundleDirectory $config.MSI
$installPath = Join-Path $env:LOCALAPPDATA "Programs\Developer Mount"
$executable = Join-Path $installPath "DeveloperMount.exe"
$helper = Join-Path $installPath "devmount-winfsp.exe"
$shortcut = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\Developer Mount\Developer Mount.lnk"
$application = $null
$installed = $false
$result = [ordered]@{
    Product = "Developer Mount"
    Version = $config.Version
    StartedAt = (Get-Date).ToString("o")
    WindowsBuild = [Environment]::OSVersion.Version.Build
    Architecture = $env:PROCESSOR_ARCHITECTURE
    NetworkDisabledBySandboxConfig = $true
    Checks = [ordered]@{}
    Success = $false
}

function Invoke-MSI {
    param(
        [Parameter(Mandatory = $true)][string[]]$Arguments
    )
    $process = Start-Process msiexec.exe `
        -ArgumentList $Arguments `
        -Wait `
        -PassThru `
        -WindowStyle Hidden
    return $process.ExitCode
}

try {
    if (-not (Test-Path -LiteralPath $msi -PathType Leaf)) {
        throw "MSI is missing: $msi"
    }
    $actualHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $msi).Hash.ToLowerInvariant()
    $result.Checks.MSIHash = $actualHash
    $result.Checks.MSIHashMatches = $actualHash -eq ([string]$config.SHA256).ToLowerInvariant()
    if (-not $result.Checks.MSIHashMatches) {
        throw "MSI SHA-256 does not match validation.json."
    }

    $msiSignature = Get-AuthenticodeSignature -LiteralPath $msi
    $result.Checks.MSISignature = $msiSignature.Status.ToString()
    if ($config.RequireSignature -and $msiSignature.Status -ne "Valid") {
        throw "MSI does not have a valid trusted Authenticode signature."
    }

    $installExitCode = Invoke-MSI -Arguments @(
        "/i",
        ('"' + $msi + '"'),
        "/qn",
        "/norestart",
        "/L*v",
        ('"' + $installLog + '"')
    )
    $result.Checks.InstallExitCode = $installExitCode
    if ($installExitCode -ne 0) {
        throw "Silent install failed with exit code $installExitCode."
    }
    $installed = $true

    $result.Checks.MainExecutableInstalled = Test-Path -LiteralPath $executable -PathType Leaf
    $result.Checks.HelperExecutableInstalled = Test-Path -LiteralPath $helper -PathType Leaf
    $result.Checks.ShortcutCreated = Test-Path -LiteralPath $shortcut -PathType Leaf
    $result.Checks.LicenseBundleInstalled = Test-Path -LiteralPath `
        (Join-Path $installPath "THIRD-PARTY-LICENSES.txt") `
        -PathType Leaf
    foreach ($name in @(
        "MainExecutableInstalled",
        "HelperExecutableInstalled",
        "ShortcutCreated",
        "LicenseBundleInstalled"
    )) {
        if (-not $result.Checks[$name]) {
            throw "Installed artifact check failed: $name"
        }
    }

    $mainInfo = (Get-Item -LiteralPath $executable).VersionInfo
    $helperInfo = (Get-Item -LiteralPath $helper).VersionInfo
    $result.Checks.MainProductVersion = $mainInfo.ProductVersion
    $result.Checks.HelperProductVersion = $helperInfo.ProductVersion
    $expectedFourPartVersion = $config.Version + ".0"
    if ($mainInfo.ProductVersion -ne $expectedFourPartVersion -or
        $helperInfo.ProductVersion -ne $expectedFourPartVersion) {
        throw "Installed executable version does not match $expectedFourPartVersion."
    }

    if ($config.RequireSignature) {
        foreach ($file in @($executable, $helper)) {
            $signature = Get-AuthenticodeSignature -LiteralPath $file
            if ($signature.Status -ne "Valid") {
                throw "Installed executable signature is not valid: $file"
            }
        }
    }

    $webView2Clients = @(
        "HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F1E7E870-EA0D-4F47-9A59-742D3BCFDD10}",
        "HKCU:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F1E7E870-EA0D-4F47-9A59-742D3BCFDD10}"
    )
    $webView2Ready = @($webView2Clients | Where-Object { Test-Path -LiteralPath $_ }).Count -gt 0
    $result.Checks.WebView2Detected = $webView2Ready
    if ($webView2Ready) {
        $application = Start-Process -FilePath $executable -PassThru
        Start-Sleep -Seconds 6
        $application.Refresh()
        $result.Checks.FirstLaunchRunning = -not $application.HasExited
        if (-not $result.Checks.FirstLaunchRunning) {
            throw "Application exited during clean-system launch."
        }

        $second = Start-Process -FilePath $executable -PassThru
        [void]$second.WaitForExit(5000)
        $result.Checks.SecondLaunchExited = $second.HasExited
        $result.Checks.InstanceCount = @(
            Get-Process DeveloperMount -ErrorAction SilentlyContinue |
                Where-Object { $_.Path -eq $executable }
        ).Count
        if (-not $second.HasExited -or $result.Checks.InstanceCount -ne 1) {
            throw "Single-instance validation failed."
        }
    }
    else {
        $result.Checks.FirstLaunchRunning = "Skipped: WebView2 not present in sandbox"
    }

    $uninstallExitCode = Invoke-MSI -Arguments @(
        "/x",
        ('"' + $msi + '"'),
        "/qn",
        "/norestart",
        "/L*v",
        ('"' + $uninstallLog + '"')
    )
    $result.Checks.UninstallExitCode = $uninstallExitCode
    if ($uninstallExitCode -ne 0) {
        throw "Silent uninstall failed with exit code $uninstallExitCode."
    }
    $installed = $false
    Start-Sleep -Seconds 1

    if ($application) {
        $application.Refresh()
        $result.Checks.RunningApplicationClosed = $application.HasExited
    }
    $result.Checks.InstallFolderRemoved = -not (Test-Path -LiteralPath $installPath)
    $result.Checks.ShortcutRemoved = -not (Test-Path -LiteralPath $shortcut)
    $runValue = Get-ItemProperty `
        "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run" `
        -Name DeveloperMount `
        -ErrorAction SilentlyContinue
    $result.Checks.LaunchAtLoginValueRemoved = $null -eq $runValue

    foreach ($name in @(
        "InstallFolderRemoved",
        "ShortcutRemoved",
        "LaunchAtLoginValueRemoved"
    )) {
        if (-not $result.Checks[$name]) {
            throw "Uninstall residue check failed: $name"
        }
    }
    $result.Success = $true
}
catch {
    $result.Error = $_.Exception.Message
}
finally {
    if ($installed) {
        try {
            [void](Invoke-MSI -Arguments @(
                "/x",
                ('"' + $msi + '"'),
                "/qn",
                "/norestart"
            ))
        }
        catch {
            $result.CleanupError = $_.Exception.Message
        }
    }
    if ($application -and -not $application.HasExited) {
        [void]$application.CloseMainWindow()
        [void]$application.WaitForExit(5000)
    }
    $result.FinishedAt = (Get-Date).ToString("o")
    [IO.File]::WriteAllText(
        $resultPath,
        ($result | ConvertTo-Json -Depth 8) + "`r`n",
        [Text.UTF8Encoding]::new($false)
    )
}

if ($result.Success) {
    Write-Host "Developer Mount clean-system validation passed."
    exit 0
}
Write-Error "Developer Mount clean-system validation failed: $($result.Error)"
exit 1
