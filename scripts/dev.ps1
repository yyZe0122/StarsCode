[CmdletBinding()]
param(
    [ValidateSet('format', 'lint', 'test', 'test-unit', 'test-integration', 'test-ui',
        'test-rust', 'test-rust-integration', 'check-generated', 'check', 'check-all',
        'build', 'install', 'uninstall', 'all')]
    [string]$Action = 'all',

    [string]$InstallDir = $env:STARSCODE_INSTALL_DIR,
    [switch]$LocalCache
)

$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot

function Get-GoExecutable {
    $command = Get-Command go -ErrorAction SilentlyContinue
    if ($command) { return $command.Source }
    foreach ($path in 'C:\Program Files\Go\bin\go.exe', (Join-Path $Root '.cache/toolchain/go/bin/go.exe')) {
        if (Test-Path -LiteralPath $path) { return $path }
    }
    throw 'Go was not found in PATH or C:\Program Files\Go\bin\go.exe.'
}

$Commands = @('starscode')

function Invoke-DevTool([string]$Tool) {
    & $Tool @args
    if ($LASTEXITCODE -ne 0) {
        throw "$Tool $($args -join ' ') failed with exit code $LASTEXITCODE"
    }
}

function Get-GoSourceFiles {
    $excludedDirectories = @('.git', '.cache', 'bin', 'dist', '.crush')
    $sourceRoots = Get-ChildItem -LiteralPath $Root -Directory |
        Where-Object { $_.Name -notin $excludedDirectories }

    $files = @(
        Get-ChildItem -LiteralPath $Root -File -Filter '*.go'
        foreach ($sourceRoot in $sourceRoots) {
            Get-ChildItem -LiteralPath $sourceRoot.FullName -Recurse -File -Filter '*.go'
        }
    )
    return @($files | Sort-Object FullName | ForEach-Object { $_.FullName })
}

function Invoke-GoFmt {
    param([Parameter(Mandatory)][bool]$Write)

    $GoFmt = Join-Path (Split-Path -Parent $Go) 'gofmt.exe'
    if (-not (Test-Path -LiteralPath $GoFmt)) {
        $GoFmt = (Get-Command gofmt -ErrorAction SilentlyContinue).Source
    }
    if (-not $GoFmt) {
        throw 'gofmt was not found next to the selected Go executable or in PATH.'
    }
    $files = @(Get-GoSourceFiles)
    $unformatted = @()
    $batchSize = 50
    for ($offset = 0; $offset -lt $files.Count; $offset += $batchSize) {
        $last = [Math]::Min($offset + $batchSize - 1, $files.Count - 1)
        $batch = @($files[$offset..$last])
        if ($Write) {
            & $GoFmt -w @batch
        }
        else {
            $unformatted += @(& $GoFmt -l @batch)
        }
        if ($LASTEXITCODE -ne 0) {
            throw "gofmt failed with exit code $LASTEXITCODE"
        }
    }

    if (-not $Write -and $unformatted.Count -gt 0) {
        throw "Go formatting check failed:`n$($unformatted -join [Environment]::NewLine)"
    }
}

function Invoke-Lint {
    Invoke-GoFmt -Write $false
    Invoke-DevTool $Go vet ./...
}

function Invoke-GoTests {
    Invoke-DevTool $Go test -timeout=30m @args ./...
}

function Invoke-Check {
    Invoke-Lint
    Invoke-GoTests
}

function Invoke-GeneratedCheck {
    Invoke-DevTool $Go run ./cmd/ipcgen -check
    Invoke-DevTool python scripts/build_wiki_offline.py --check
    Invoke-DevTool python -B scripts/test_check_codex_protocol.py
}

function Invoke-UITests {
    Invoke-DevTool npm.cmd --prefix desktop/ui run build
    Invoke-DevTool npm.cmd --prefix desktop/ui test
}

function Invoke-RustTests {
    Invoke-DevTool cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml @args
}

function Invoke-RustIntegrationTests {
    Invoke-DevTool $Go mod download
    Invoke-RustTests '--' --include-ignored
}

function Invoke-Build {
    $binDirectory = Join-Path $Root 'bin'
    New-Item -ItemType Directory -Force -Path $binDirectory | Out-Null
    foreach ($command in $Commands) {
        Invoke-DevTool $Go build -trimpath -o (Join-Path $binDirectory "$command.exe") "./cmd/$command"
    }
}

function Get-InstallDirectory {
    if (-not [string]::IsNullOrWhiteSpace($InstallDir)) {
        return $InstallDir
    }
    if (-not [string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
        return (Join-Path $env:LOCALAPPDATA 'Programs\StarsCode\bin')
    }
    return (Join-Path $env:USERPROFILE 'StarsCode\bin')
}

function Invoke-Install {
    Invoke-Build
    $destination = Get-InstallDirectory
    New-Item -ItemType Directory -Force -Path $destination | Out-Null
    $binDirectory = Join-Path $Root 'bin'
    foreach ($name in @('starscode.exe')) {
        Copy-Item -LiteralPath (Join-Path $binDirectory $name) -Destination (Join-Path $destination $name) -Force
    }
    Write-Host "Installed to $destination : starscode"
    $pathEntries = $env:PATH -split ';'
    if ($pathEntries -notcontains $destination) {
        Write-Host "Add to PATH (or open a new terminal after user install.ps1 PATH update):"
        Write-Host "  $destination"
    }
}

function Invoke-Uninstall {
    $destination = Get-InstallDirectory
    foreach ($name in @('starscode.exe')) {
        $path = Join-Path $destination $name
        if (Test-Path -LiteralPath $path) {
            Remove-Item -LiteralPath $path -Force
        }
    }
    Write-Host "Removed from $destination : starscode"
}

$saved = @{}
Push-Location $Root
try {
    if ($Action -notin 'test-ui', 'test-rust') {
        $Go = Get-GoExecutable
        $cacheDirs = @{ GOCACHE = 'go-build'; GOMODCACHE = 'gomod'; GOPATH = 'gopath' }
        foreach ($name in $cacheDirs.Keys) {
            $current = [Environment]::GetEnvironmentVariable($name)
            if ($LocalCache -or [string]::IsNullOrWhiteSpace($current)) {
                $saved[$name] = $current
                $path = Join-Path $Root ".cache/$($cacheDirs[$name])"
                [void][IO.Directory]::CreateDirectory($path)
                [Environment]::SetEnvironmentVariable($name, $path)
            }
        }
        $saved['GOTELEMETRY'] = $env:GOTELEMETRY
        $saved['CGO_ENABLED'] = $env:CGO_ENABLED
        $env:GOTELEMETRY = 'off'
        $env:CGO_ENABLED = '0'
    }

    switch ($Action) {
        'format' {
            Invoke-GoFmt -Write $true
        }
        'lint' {
            Invoke-Lint
        }
        'test' {
            Invoke-GoTests
        }
        'test-unit' {
            Invoke-GoTests -short
        }
        'test-integration' {
            Invoke-GoTests -count=1
        }
        'test-ui' {
            Invoke-UITests
        }
        'test-rust' {
            Invoke-RustTests
        }
        'test-rust-integration' {
            Invoke-RustIntegrationTests
        }
        'check-generated' {
            Invoke-GeneratedCheck
        }
        'check' {
            Invoke-Check
        }
        'check-all' {
            Invoke-Lint
            Invoke-GeneratedCheck
            Invoke-GoTests -count=1
            Invoke-UITests
            Invoke-RustIntegrationTests
        }
        'build' {
            Invoke-Build
        }
        'install' {
            Invoke-Install
        }
        'uninstall' {
            Invoke-Uninstall
        }
        'all' {
            Invoke-Check
            Invoke-Build
            & (Join-Path $Root 'bin/starscode.exe') version
            if ($LASTEXITCODE -ne 0) { throw 'starscode version failed' }
        }
    }
}
finally {
    foreach ($name in $saved.Keys) {
        [Environment]::SetEnvironmentVariable($name, $saved[$name])
    }
    Pop-Location
}
