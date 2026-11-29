$ErrorActionPreference = "Stop"

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$root = Split-Path -Parent $scriptDir
$output = if ($args.Count -gt 0) { $args[0] } else { Join-Path $root "dist\benchmark-gate.out" }

New-Item -ItemType Directory -Path (Split-Path -Parent $output) -Force | Out-Null
Push-Location $root
try {
    $benchmarkOutput = @(go test ./internal/server ./internal/transport -bench . -benchmem -run '^$')
    if ($LASTEXITCODE -ne 0) {
        throw "benchmark execution failed"
    }
    $benchmarkOutput | ForEach-Object { Write-Host $_ }
    [IO.File]::WriteAllLines($output, $benchmarkOutput, [Text.UTF8Encoding]::new($false))
    go run ./cmd/devmount-benchgate -input $output -thresholds (Join-Path $root "benchmarks\thresholds.json")
    if ($LASTEXITCODE -ne 0) {
        throw "benchmark gate failed"
    }
}
finally {
    Pop-Location
}
