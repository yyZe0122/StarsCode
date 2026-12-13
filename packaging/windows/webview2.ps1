# Called only for a missing runtime, in the installer's private temporary folder.
Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'
$setup = Join-Path $PSScriptRoot 'MicrosoftEdgeWebview2Setup.exe'
$url = 'https://go.microsoft.com/fwlink/p/?LinkId=2124703'

try {
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $setup -TimeoutSec 120
    $file = [IO.File]::OpenRead($setup)
    try {
        $signature = Get-AuthenticodeSignature -LiteralPath $setup
        if ($signature.Status -ne 'Valid' -or
            $signature.SignerCertificate.GetNameInfo('SimpleName', $false) -cne 'Microsoft Corporation' -or
            $signature.SignerCertificate.Subject -cnotmatch '(^|, )O=Microsoft Corporation(,|$)') {
            throw 'The WebView2 bootstrapper does not have a valid Microsoft signature.'
        }
        $process = Start-Process -FilePath $setup -ArgumentList '/silent', '/install' -Wait -PassThru
        if ($process.ExitCode -ne 0) { throw "WebView2 setup failed ($($process.ExitCode))" }
    } finally {
        $file.Dispose()
    }
} finally {
    [IO.File]::Delete($setup)
}
