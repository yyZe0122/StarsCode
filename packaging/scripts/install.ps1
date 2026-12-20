# Installs StarsCode user-wide on Windows (no admin).
# - Copies starscode.exe into %LOCALAPPDATA%\Programs\StarsCode\bin
# - Adds that directory to the user PATH
# - Seeds %USERPROFILE%\.starscode\agent.json + env when missing (flat home root)
# apiKey may use {env:}, {file:}, or a literal string.
param(
    [string]$Repository = $env:STARSCODE_REPOSITORY,
    [string]$Version = $env:STARSCODE_VERSION,
    [string]$InstallDir = $env:STARSCODE_INSTALL_DIR,
    [string]$ConfigDir = $env:STARSCODE_CONFIG_DIR
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

if ([string]::IsNullOrWhiteSpace($Repository)) {
    $Repository = 'yyZe0122/StarsCode'
}

if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = 'latest'
}
if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
        $InstallDir = Join-Path $env:USERPROFILE 'StarsCode\bin'
    } else {
        $InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\StarsCode\bin'
    }
}
if ([string]::IsNullOrWhiteSpace($ConfigDir)) {
    if (-not [string]::IsNullOrWhiteSpace($env:STARSCODE_HOME)) {
        $ConfigDir = $env:STARSCODE_HOME
    } else {
        $ConfigDir = Join-Path $env:USERPROFILE '.starscode'
    }
}

$architecture = $env:PROCESSOR_ARCHITEW6432
if ([string]::IsNullOrWhiteSpace($architecture)) {
    $architecture = $env:PROCESSOR_ARCHITECTURE
}
switch ($architecture.ToUpperInvariant()) {
    'AMD64' { $arch = 'amd64' }
    'ARM64' { $arch = 'arm64' }
    default { throw "Unsupported Windows architecture: $architecture" }
}

function Test-StableRelease($Release) {
    return $Release.draft -eq $false -and $Release.prerelease -eq $false -and
        $Release.tag_name -cmatch '^v[0-9]+\.[0-9]+\.[0-9]+$'
}

function Get-ReleaseTag {
    param([string]$Repo, [string]$Requested)
    if ($Requested -ne 'latest') {
        if ($Requested.StartsWith('v')) { return $Requested }
        return "v$Requested"
    }
    $apiLatest = "https://api.github.com/repos/$Repo/releases/latest"
    try {
        $rel = Invoke-RestMethod -UseBasicParsing -Uri $apiLatest
        if (Test-StableRelease $rel) {
            return [string]$rel.tag_name
        }
    } catch {
        # no non-prerelease latest
    }
    $apiList = "https://api.github.com/repos/$Repo/releases?per_page=20"
    try {
        $list = Invoke-RestMethod -UseBasicParsing -Uri $apiList
    } catch {
        throw "Could not list releases for $Repo. Set STARSCODE_VERSION=vX.Y.Z. $_"
    }
    foreach ($rel in $list) {
        if (Test-StableRelease $rel) {
            return [string]$rel.tag_name
        }
    }
    throw "No stable release found for $Repo. Use -Version to select an explicit tag."
}

function Install-UserConfig {
    param([string]$Dir, [string]$ExamplePath)
    $Dir = (New-Item -ItemType Directory -Force -Path $Dir).FullName
    $utf8 = New-Object System.Text.UTF8Encoding($false)
    $jsonPath = Join-Path $Dir 'agent.json'
    $localPath = Join-Path $Dir 'agent.local.json'
    $envPath = Join-Path $Dir 'env'
    if (-not (Test-Path -LiteralPath $jsonPath) -and -not (Test-Path -LiteralPath $localPath)) {
        if (-not [string]::IsNullOrWhiteSpace($ExamplePath) -and (Test-Path -LiteralPath $ExamplePath)) {
            $raw = [System.IO.File]::ReadAllText($ExamplePath, $utf8)
            $raw = $raw -replace '(?m)^\s*"\$schema"\s*:[^\r\n]+[\r\n]*', ''
        } else {
            $raw = @'
{
  "model": "deepseek1/deepseek-chat",
  "provider": {
    "deepseek1": {
      "type": "openai-compatible",
      "options": {
        "baseURL": "https://api.deepseek.com/v1",
        "apiKey": "{env:DEEPSEEK1_API_KEY}"
      },
      "models": {
        "deepseek-chat": {
          "name": "DeepSeek Chat"
        }
      }
    }
  }
}
'@
        }
        [System.IO.File]::WriteAllText($jsonPath, $raw, $utf8)
        Write-Host "  config: created $jsonPath"
    } else {
        Write-Host "  config: kept existing under $Dir"
    }
    if (-not (Test-Path -LiteralPath $envPath)) {
        $template = @'
# Optional KEY=value (loaded by starscode; does not override existing process env).
# Pair with apiKey "{env:DEEPSEEK1_API_KEY}" / "{env:DEEPSEEK2_API_KEY}" in agent.json, or literal / {file:...}.
# Do not commit secrets.
#
DEEPSEEK1_API_KEY=
DEEPSEEK2_API_KEY=
OPENAI_API_KEY=
ANTHROPIC_API_KEY=
GEMINI_API_KEY=
'@
        [System.IO.File]::WriteAllText($envPath, $template + [Environment]::NewLine, $utf8)
        Write-Host "  env: created $envPath (fill keys as needed)"
    } else {
        Write-Host "  env: kept existing $envPath"
    }
}

$tag = Get-ReleaseTag -Repo $Repository -Requested $Version
$verNum = $tag.Substring(1)

if ($tag -cin 'v2.0.0', 'v2.1.0', 'v2.2.1') {
    $asset = "starscode_${verNum}_windows_${arch}.zip"
} else {
    $target = if ($arch -ceq 'arm64') { 'ARM64' } else { 'x64' }
    $asset = "StarsCode-CLI-${verNum}-Windows-${target}.zip"
}
$baseUrl = "https://github.com/$Repository/releases/download/$tag"

Write-Host "Installing StarsCode $tag ($arch) ..."
Write-Host "  binaries -> $InstallDir"
Write-Host "  config   -> $ConfigDir"

$tempDir = Join-Path ([IO.Path]::GetTempPath()) ('starscode-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tempDir | Out-Null
try {
    $archivePath = Join-Path $tempDir $asset
    $checksumPath = Join-Path $tempDir 'checksums.txt'
    Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/$asset" -OutFile $archivePath
    Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/checksums.txt" -OutFile $checksumPath

    $expected = $null
    foreach ($line in Get-Content -LiteralPath $checksumPath) {
        if ($line -cnotmatch '^([0-9a-f]{64})  (\S+)\z') {
            throw 'Invalid checksum list.'
        }
        if ($Matches[2] -ieq $asset) {
            if ($Matches[2] -cne $asset -or $expected) { throw "Invalid checksum entry for $asset." }
            $expected = $Matches[1]
        }
    }
    if ([string]::IsNullOrWhiteSpace($expected)) {
        throw "No checksum entry found for $asset."
    }

    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $archivePath).Hash.ToLowerInvariant()
    if ($actual -ne $expected) {
        throw "Checksum verification failed for $asset."
    }

    Expand-Archive -LiteralPath $archivePath -DestinationPath $tempDir -Force
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null

    $bins = @('starscode.exe')
    foreach ($name in $bins) {
        $src = Join-Path $tempDir $name
        if (-not (Test-Path -LiteralPath $src)) {
            throw "Archive missing $name"
        }
        Copy-Item -LiteralPath $src -Destination (Join-Path $InstallDir $name) -Force
    }

    $example = Join-Path $tempDir 'configs\agent.json.example'
    if (-not (Test-Path -LiteralPath $example)) {
        $example = ''
    }
    Install-UserConfig -Dir $ConfigDir -ExamplePath $example

    if ($env:STARSCODE_NO_PATH_UPDATE -ne '1') {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $pathEntries = @()
        if (-not [string]::IsNullOrWhiteSpace($userPath)) {
            $pathEntries = $userPath.Split(';')
        }
        if ($pathEntries -notcontains $InstallDir) {
            $newUserPath = (($pathEntries + $InstallDir) | Where-Object { -not [string]::IsNullOrWhiteSpace($_) }) -join ';'
            [Environment]::SetEnvironmentVariable('Path', $newUserPath, 'User')
            Write-Host "  PATH (user): added $InstallDir"
        }
        if (($env:Path.Split(';')) -notcontains $InstallDir) {
            $env:Path = $InstallDir + ';' + $env:Path
        }
    }

    Write-Host ""
    Write-Host "Installed StarsCode $tag"
    Write-Host "  $InstallDir\starscode.exe"
    Write-Host ""
    Write-Host "API key (pick one; nothing is forced):"
    Write-Host "  1) Edit $ConfigDir\env  (e.g. DEEPSEEK1_API_KEY=...)"
    Write-Host "  2) Set user/process env:  `$env:DEEPSEEK1_API_KEY = '...'"
    Write-Host "  3) Literal apiKey string in $ConfigDir\agent.json"
    Write-Host "  4) apiKey `"{file:path}`" relative to config dir"
    Write-Host ""
    Write-Host "Open a new terminal if PATH just updated, then:"
    Write-Host "  starscode"
    Write-Host "  starscode version"
} finally {
    if (Test-Path -LiteralPath $tempDir) {
        Remove-Item -LiteralPath $tempDir -Recurse -Force
    }
}
