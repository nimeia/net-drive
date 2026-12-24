param(
    [Parameter(Mandatory = $true)]
    [string]$Msi,
    [string]$AllowedDrives = "",
    [string]$ForcedDrive = "",
    [string]$Log = ""
)

$ErrorActionPreference = "Stop"
if (-not (Test-Path -LiteralPath $Msi)) {
    throw "MSI not found: $Msi"
}
if (-not $Log) {
    $Log = Join-Path ([IO.Path]::GetTempPath()) "DeveloperMount-silent-install.log"
}

$args = @("/i", $Msi, "/qn", "/norestart", "/L*v", $Log)
if ($AllowedDrives) {
    $args += "ALLOWEDDRIVES=$AllowedDrives"
}
if ($ForcedDrive) {
    $args += "FORCEDDRIVE=$ForcedDrive"
}

Write-Output "msiexec $($args -join ' ')"
$process = Start-Process -FilePath "msiexec.exe" -ArgumentList $args -Wait -PassThru
if ($process.ExitCode -ne 0) {
    throw "silent install failed with exit code $($process.ExitCode); log $Log"
}
Write-Output "silent install ok log=$Log"
