# Build from a clean checkout after running npm --prefix desktop/ui ci.
[CmdletBinding()]
param([ValidateNotNullOrEmpty()][string]$Tag)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

function Invoke-DesktopTool([string]$Tool) {
    & $Tool @args
    if ($LASTEXITCODE -ne 0) { throw "$Tool $($args[0]) failed (exit $LASTEXITCODE)." }
}

function Assert-DesktopSource {
    if ((Invoke-DesktopTool git.exe rev-parse --verify HEAD) -cne $commit -or
        (Invoke-DesktopTool git.exe --no-optional-locks status --porcelain --untracked-files=all) -or
        (Invoke-DesktopTool git.exe ls-files --cached --ignored --exclude-standard)) {
        throw 'Build both executables from the same clean checkout without tracked ignored files.'
    }
    if ($Tag -and (Invoke-DesktopTool git.exe rev-parse --verify "refs/tags/$Tag^{commit}") -cne $commit) {
        throw "Tag $Tag must point to HEAD ($commit)."
    }
}

function Assert-DesktopAssets {
    $dist = Join-Path $root 'desktop\ui\dist'
    $files = @(Get-ChildItem -LiteralPath $dist -Force -Recurse | ForEach-Object {
        $_.FullName.Substring($dist.Length + 1).Replace('\', '/')
    })
    $js = @($files -cmatch '^assets/index-[0-9A-Za-z_-]+\.js$')
    $css = @($files -cmatch '^assets/index-[0-9A-Za-z_-]+\.css$')
    if ($files.Count -ne 4 -or $files -cnotcontains 'index.html' -or $files -cnotcontains 'assets' -or
        $js.Count -ne 1 -or $css.Count -ne 1) {
        throw 'Expected only index.html and its compiled JavaScript and CSS in desktop/ui/dist.'
    }
    $index = Get-Content -LiteralPath (Join-Path $dist 'index.html') -Raw -Encoding UTF8
    foreach ($asset in $js + $css) {
        if (!$index.Contains("./$asset") -or !(Test-Path -LiteralPath (Join-Path $dist $asset) -PathType Leaf)) {
            throw "Missing or unreferenced desktop asset $asset."
        }
    }
}

$root = Split-Path -Parent $PSScriptRoot
$target = Join-Path $root 'desktop\src-tauri\target'
$release = Join-Path $target 'release'
$core = Join-Path $release 'starscode.exe'
$desktop = Join-Path $release 'starscode-desktop.exe'
$saved = @{}
foreach ($name in 'GOOS','GOARCH','CGO_ENABLED','GOWORK','CARGO_ENCODED_RUSTFLAGS','TAURI_CONFIG','STARSCODE_CORE_SHA256') {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name)
}

Push-Location -LiteralPath $root
try {
    if ($env:OS -ne 'Windows_NT' -or (Invoke-DesktopTool git.exe rev-parse --show-prefix)) {
        throw 'Build on Windows from the StarsCode repository.'
    }
    if ($Tag -and $Tag -cnotmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?\z') {
        throw 'Expected a release tag such as v1.2.3 or v1.2.3-rc.1.'
    }
    $commit = Invoke-DesktopTool git.exe rev-parse --verify HEAD
    Assert-DesktopSource
    $manifest = 'desktop/src-tauri/Cargo.toml'
    if ($Tag) {
        $version = $Tag.Substring(1)
    } else {
        $metadata = Invoke-DesktopTool cargo.exe metadata --locked --no-deps --format-version 1 --manifest-path $manifest |
            ConvertFrom-Json
        $version = "$($metadata.packages[0].version)-candidate.g$($commit.Substring(0, 12))"
    }
    $timestamp = Invoke-DesktopTool git.exe show -s --format=%ct $commit
    $utc = [DateTimeOffset]::FromUnixTimeSeconds($timestamp).UtcDateTime
    $date = $utc.ToString('yyyy-MM-ddTHH:mm:ssZ', [Globalization.CultureInfo]::InvariantCulture)

    # Use only locally installed tools from the checked-in npm lock.
    $checkPackages = @'
const fs = require('node:fs');
const packages = require('./desktop/ui/package-lock.json').packages;
for (const [path, pkg] of Object.entries(packages)) {
  if (!path) continue;
  const file = './desktop/ui/' + path + '/package.json';
  if (pkg.optional && !fs.existsSync(file)) continue;
  if (require(file).version !== pkg.version) throw Error('Wrong version of ' + path);
}
for (const tool of ['tsc', 'vite']) fs.accessSync('./desktop/ui/node_modules/.bin/' + tool + '.cmd');
'@
    try {
        Invoke-DesktopTool node.exe -e $checkPackages | Out-Host
    } catch {
        throw "Run npm --prefix desktop/ui ci before building. $_"
    }
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'
    $pkg = 'github.com/yyZe0122/starscode/v2/internal/version'
    $ldflags = "-s -w -X $pkg.Version=$version -X $pkg.Commit=$commit -X $pkg.Date=$date"
    [void][IO.Directory]::CreateDirectory($release)
    Invoke-DesktopTool go.exe build -mod=readonly -buildvcs=true -trimpath -ldflags $ldflags -o $core ./cmd/starscode-desktop-core | Out-Host
    $info = @(Invoke-DesktopTool go.exe version -m $core)
    if ($info -cnotcontains "`tpath`tgithub.com/yyZe0122/starscode/v2/cmd/starscode-desktop-core" -or
        $info -cnotcontains "`tbuild`tvcs.revision=$commit" -or $info -cnotcontains "`tbuild`tvcs.modified=false") {
        throw 'Expected the dedicated desktop Core from this clean commit.'
    }
    $coreHash = (Get-FileHash -LiteralPath $core -Algorithm SHA256).Hash.ToLowerInvariant()

    # Build Tauri's release protocol directly so no beforeBuildCommand can replace the checked UI.
    Invoke-DesktopTool npm.cmd --prefix desktop/ui run build | Out-Host
    Assert-DesktopAssets
    $env:STARSCODE_CORE_SHA256 = $coreHash
    $env:TAURI_CONFIG = @{ version = $version } | ConvertTo-Json -Compress
    $cargoHome = if ($env:CARGO_HOME) { $env:CARGO_HOME } else { Join-Path $HOME '.cargo' }
    $env:CARGO_ENCODED_RUSTFLAGS = "--remap-path-prefix=$root=.", "--remap-path-prefix=$cargoHome=/cargo" -join [char]31
    $triple = 'x86_64-pc-windows-msvc'
    $buildArgs = @('build', '--locked', '--release', '--target', $triple, '--target-dir', $target,
        '--manifest-path', $manifest, '--features', 'tauri/custom-protocol', '--bin', 'starscode-desktop')
    Invoke-DesktopTool cargo.exe @buildArgs | Out-Host
    # A prior native Cargo build may have hard-linked this name to its own cache.
    if (Test-Path -LiteralPath $desktop -PathType Leaf) { Remove-Item -LiteralPath $desktop }
    Copy-Item -LiteralPath (Join-Path $target "$triple\release\starscode-desktop.exe") -Destination $desktop

    Assert-DesktopSource
    if ([Diagnostics.FileVersionInfo]::GetVersionInfo($desktop).ProductVersion -cne $version -or
        ![Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($desktop)).Contains($coreHash) -or
        (Get-FileHash -LiteralPath $core -Algorithm SHA256).Hash -ne $coreHash) {
        throw 'Desktop version or paired Core SHA-256 differs from this build.'
    }
    [pscustomobject]@{
        Version = $version
        Commit = $commit
        CorePath = $core
        DesktopPath = $desktop
        CoreSHA256 = $coreHash
        DesktopSHA256 = (Get-FileHash -LiteralPath $desktop -Algorithm SHA256).Hash.ToLowerInvariant()
    }
} finally {
    foreach ($name in $saved.Keys) { [Environment]::SetEnvironmentVariable($name, $saved[$name]) }
    Pop-Location
}
