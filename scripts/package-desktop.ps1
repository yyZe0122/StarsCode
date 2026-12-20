# Build a paired Windows desktop installer, then inspect it without running it.
[CmdletBinding()]
param([ValidateNotNullOrEmpty()][string]$Tag)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

function Assert-Executable {
    param([string]$Path, [int]$Machine, [int]$Magic)

    $reader = [IO.BinaryReader]::new([IO.File]::OpenRead($Path))
    try {
        if ($reader.ReadUInt16() -ne 0x5a4d) { throw "Missing DOS header in $Path" }
        $reader.BaseStream.Position = 0x3c
        $reader.BaseStream.Position = $reader.ReadUInt32()
        if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne $Machine) {
            throw "Invalid PE signature or wrong architecture in $Path"
        }
        $reader.BaseStream.Position += 16
        $flags = $reader.ReadUInt16()
        if (($flags -band 0x2002) -ne 2 -or $reader.ReadUInt16() -ne $Magic) {
            throw "Unexpected executable format in $Path"
        }
    } finally {
        $reader.Dispose()
    }
}

function Assert-FileHash {
    param([string]$Path, [string]$Expected)

    if ((Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash -ne $Expected) {
        throw "SHA-256 mismatch for $Path"
    }
}

function Assert-ProductVersion {
    param([string]$Path, [string]$Version)

    if ([Diagnostics.FileVersionInfo]::GetVersionInfo($Path).ProductVersion -cne $Version) {
        throw "Expected product version $Version in $Path"
    }
}

$root = Split-Path -Parent $PSScriptRoot
$source = Join-Path $root 'packaging\windows'
$makensis = (Get-Command makensis.exe -CommandType Application | Select-Object -First 1).Source
$sevenZip = (Get-Command 7z.exe -CommandType Application | Select-Object -First 1).Source

$build = Join-Path $PSScriptRoot 'build-desktop.ps1'
$pair = if ($PSBoundParameters.ContainsKey('Tag')) { & $build -Tag $Tag } else { & $build }
$version = $pair.Version
if ($pair -is [array] -or $pair.Commit -cnotmatch '^[0-9a-f]{40}\z' -or
    $version -cnotmatch '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?\z') {
    throw 'Invalid desktop build result.'
}
if ($Tag) {
    if ("v$version" -cne $Tag) { throw "Build version does not match $Tag" }
} elseif ($version -cnotmatch '-candidate\.g([0-9a-f]+)\z' -or !$pair.Commit.StartsWith($Matches[1])) {
    throw "Candidate version does not match commit $($pair.Commit)"
}

$core = $pair.CorePath
$desktop = $pair.DesktopPath
if ($core -cnotmatch '^(?:[A-Za-z]:\\|\\\\)' -or [IO.Path]::GetFileName($core) -cne 'starscode.exe' -or
    $desktop -cne (Join-Path ([IO.Path]::GetDirectoryName($core)) 'starscode-desktop.exe')) {
    throw 'Expected the desktop executable and Core in the same build directory.'
}
Assert-FileHash $core $pair.CoreSHA256
Assert-FileHash $desktop $pair.DesktopSHA256
$updateKey = & (Join-Path $PSScriptRoot 'desktop-update-key.ps1') -Tag $Tag -Commit $pair.Commit
$updateArgs = @()
if ($updateKey) {
    $updateArgs = @("/DUPDATE_DESKTOP=$($pair.DesktopSHA256)", "/DUPDATE_CORE=$($pair.CoreSHA256)")
}

$out = Join-Path $root 'desktop\src-tauri\target\installer'
$installer = Join-Path $out "starscode-desktop_${version}_windows_amd64_unsigned.exe"
$scratch = Join-Path $out ([guid]::NewGuid().ToString('N'))
$setup = Join-Path $scratch ([IO.Path]::GetFileName($installer))
$entries = @(
    '.install\starscode.exe', '.install\starscode-desktop.exe', '.install\LICENSE',
    '.install\Uninstall.exe', '$PLUGINSDIR\System.dll', '$PLUGINSDIR\webview2.ps1'
)

[void][IO.Directory]::CreateDirectory($scratch)
try {
    [IO.File]::Delete($installer)
    $numericVersion = ($version -split '-', 2)[0] + '.0'
    & $makensis /V2 /NOCONFIG /INPUTCHARSET UTF8 /WX "/DOUTPUT=$setup" "/DVERSION=$version" `
        "/DNUMERIC_VERSION=$numericVersion" "/DCORE=$core" "/DDESKTOP=$desktop" `
        @updateArgs (Join-Path $source 'desktop.nsi') | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "makensis failed ($LASTEXITCODE)" }

    # Standard Unicode NSIS uses a PE32 stub for both setup and uninstall.
    Assert-Executable $setup 0x14c 0x10b
    Assert-ProductVersion $setup $version
    $listing = & $sevenZip l -tNsis -slt -ba $setup
    if ($LASTEXITCODE -ne 0) { throw "7-Zip could not list the NSIS archive ($LASTEXITCODE)" }
    $paths = @($listing -cmatch '^Path = ' -creplace '^Path = ', '')
    if ((($paths | Sort-Object) -join '|') -cne (($entries | Sort-Object) -join '|')) {
        throw "Unexpected NSIS contents: $($paths -join ', ')"
    }
    & $sevenZip e -tNsis -y "-o$scratch" $setup | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "7-Zip could not extract the NSIS archive ($LASTEXITCODE)" }

    $packedCore = Join-Path $scratch 'starscode.exe'
    $packedDesktop = Join-Path $scratch 'starscode-desktop.exe'
    Assert-FileHash $packedCore $pair.CoreSHA256
    Assert-FileHash $packedDesktop $pair.DesktopSHA256
    Assert-FileHash (Join-Path $scratch 'LICENSE') (Get-FileHash -LiteralPath (Join-Path $root 'LICENSE')).Hash
    Assert-FileHash (Join-Path $scratch 'webview2.ps1') (Get-FileHash -LiteralPath (Join-Path $source 'webview2.ps1')).Hash
    Assert-Executable $packedCore 0x8664 0x20b
    Assert-Executable $packedDesktop 0x8664 0x20b
    Assert-ProductVersion $packedDesktop $version
    Assert-Executable (Join-Path $scratch 'Uninstall.exe') 0x14c 0x10b

    # Go's -X strings are NUL-terminated. Rust embeds the lowercase digest.
    $goImage = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($packedCore))
    if (!$goImage.Contains("$version`0") -or !$goImage.Contains("$($pair.Commit)`0")) {
        throw 'Missing Core version or commit in the packaged executable.'
    }
    $desktopImage = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($packedDesktop))
    if (!$desktopImage.Contains($pair.CoreSHA256.ToLowerInvariant()) -or
        ($updateKey -and !$desktopImage.Contains($updateKey))) {
        throw 'The packaged desktop lacks its expected Core SHA-256 or update key.'
    }

    [IO.File]::Move($setup, $installer)
    Get-FileHash -LiteralPath $installer -Algorithm SHA256
} finally {
    foreach ($entry in $entries) {
        [IO.File]::Delete((Join-Path $scratch ([IO.Path]::GetFileName($entry))))
    }
    [IO.File]::Delete($setup)
    [IO.Directory]::Delete($scratch)
}
