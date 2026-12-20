# Only the stable desktop job of this repository's tagged release can opt in.
param([string]$Tag, [string]$Commit)

if ($env:GITHUB_ACTIONS -cne 'true' -or !$Tag -or $Tag.Contains('-')) { return }
if ($Tag -cnotmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\z' -or
    $env:GITHUB_REPOSITORY -cne 'yyZe0122/StarsCode' -or $env:GITHUB_JOB -cne 'desktop' -or
    $env:GITHUB_EVENT_NAME -cne 'push' -or $env:GITHUB_SHA -cne $Commit -or
    $env:GITHUB_REF -cne "refs/tags/$Tag" -or
    $env:GITHUB_WORKFLOW_REF -cne "yyZe0122/StarsCode/.github/workflows/release.yml@refs/tags/$Tag") {
    throw 'A stable Actions build must match the tagged desktop release job.'
}
$key = $env:STARSCODE_UPDATE_PUBLIC_KEY
if ($key -cnotmatch '^[a-zA-Z0-9+/]{512}\z') { throw 'Missing or invalid desktop update public key.' }
$modulus = [Convert]::FromBase64String($key)
if (($modulus[0] -band 128) -eq 0 -or ($modulus[383] -band 1) -eq 0) {
    throw 'Expected an RSA-3072 update public key.'
}
$key
