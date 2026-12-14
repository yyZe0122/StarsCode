$ErrorActionPreference = 'Stop'

# Avoid the 8.3 profile alias in the runner's default TEMP.
if ($env:RUNNER_TEMP -notmatch '^[a-z]:\\' -or -not [IO.Directory]::Exists($env:RUNNER_TEMP)) {
    throw 'Expected an existing local RUNNER_TEMP directory.'
}
try {
    $root = [IO.Path]::GetFullPath($env:RUNNER_TEMP)
    $temp = New-Item -ItemType Directory -Path $root -Name ([IO.Path]::GetRandomFileName())
    $env:TMP = $env:TEMP = $env:GOTMPDIR = $temp.FullName
} catch {
    throw 'Could not create the Windows check directory under RUNNER_TEMP.'
}

# Some hosted runners default to group ownership. Change only this step's token.
$identity = [Security.Principal.WindowsIdentity]::GetCurrent([Security.Principal.TokenAccessLevels]::Query)
$user = $identity.User
$owner = $identity.Owner
$identity.Dispose()
if (-not $user.Equals($owner)) {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Security.Principal;

public static class WindowsCheckOwner {
    [DllImport("advapi32.dll", SetLastError = true)]
    static extern bool SetTokenInformation(SafeHandle token, int infoClass, ref IntPtr owner, int size);

    public static void UseCurrentUser() {
        const int TokenOwner = 4;
        const TokenAccessLevels access = TokenAccessLevels.Query | TokenAccessLevels.AdjustDefault;
        using (var identity = WindowsIdentity.GetCurrent(access)) {
            var sid = new byte[identity.User.BinaryLength];
            identity.User.GetBinaryForm(sid, 0);
            var pin = GCHandle.Alloc(sid, GCHandleType.Pinned);
            try {
                // TOKEN_OWNER contains one pointer to the user SID.
                var owner = pin.AddrOfPinnedObject();
                if (!SetTokenInformation(identity.AccessToken, TokenOwner, ref owner, IntPtr.Size)) {
                    int error = Marshal.GetLastWin32Error();
                    throw new Win32Exception(error, "SetTokenInformation(TokenOwner) failed with error " + error);
                }
            } finally {
                pin.Free();
            }
        }
    }
}
'@
    [WindowsCheckOwner]::UseCurrentUser()
}

# Verify the effective owner of an ordinary file created by a child process.
& (Get-Process -Id $PID).Path -NoProfile -NonInteractive -Command '
    try { [IO.File]::Create((Join-Path $env:TMP owner.probe)).Dispose() }
    catch { exit 1 }
'
if ($LASTEXITCODE -ne 0) {
    throw 'The Windows check child process could not create its probe file.'
}
try {
    $probe = Join-Path $env:TMP 'owner.probe'
    $fileOwner = (Get-Acl -LiteralPath $probe).GetOwner([Security.Principal.SecurityIdentifier])
    Remove-Item -LiteralPath $probe
} catch {
    throw 'Could not inspect or remove the Windows check probe file.'
}
if (-not $user.Equals($fileOwner)) {
    throw 'Files created by Windows check child processes must belong to the current user.'
}
