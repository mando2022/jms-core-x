[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$LicensePublicKey,
    [Parameter(Mandatory=$true)][string]$LicenseServerUrl,
    [string]$Destination,
    [switch]$Lab
)

$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
$key = $LicensePublicKey.Trim()
if ($key -notmatch '^[A-Za-z0-9_+/-]{43}=?$') { throw 'Pass the one-line base64 Ed25519 public verification key.' }
$base64 = $key.Replace('-', '+').Replace('_', '/').TrimEnd('=') + '='
if ([Convert]::FromBase64String($base64).Length -ne 32) { throw 'The public key must contain 32 bytes.' }

$issuer = $null
if ($LicenseServerUrl -notmatch '^https://[A-Za-z0-9.:-]+(/[A-Za-z0-9._/-]*)?$' -or
    -not [Uri]::TryCreate($LicenseServerUrl, [UriKind]::Absolute, [ref]$issuer) -or
    $issuer.Scheme -ne 'https' -or $issuer.UserInfo -or $issuer.Query -or $issuer.Fragment) {
    throw 'Specify the JMS HTTPS issuer base URL without credentials, query, or fragment.'
}
if (-not $Lab -and ($issuer.IsLoopback -or $issuer.Host -match '(?i)(^|\.)(example|invalid|localhost|test)$' -or $issuer.Host -match '(?i)^(.+\.)?example\.(com|net|org)$')) {
    throw 'The production public build requires the real JMS issuer, not a loopback or example host.'
}
if (-not $Destination) { $Destination = Join-Path $Root 'release' }
[IO.Directory]::CreateDirectory($Destination) | Out-Null
$Destination = (Resolve-Path -LiteralPath $Destination).Path
$id = 'CoreX-JMS-REV28-Windows-x64'
if ($Lab) { $id += '-QA-ONLY' } else { $id += '-Public' }
$target = Join-Path $Destination "$id.zip"
if (Test-Path -LiteralPath $target) { throw "Output already exists: $target" }

function Invoke-Step([string]$Program, [string[]]$Arguments) {
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Program exited $LASTEXITCODE" }
}

$tmp = Join-Path $Destination ('.stage-' + [Guid]::NewGuid().ToString('N'))
$previousGoOS = $env:GOOS
$previousGoArch = $env:GOARCH
$previousCGO = $env:CGO_ENABLED
Push-Location -LiteralPath $Root
try {
    $expectedNode = (Get-Content -Raw -LiteralPath 'frontend-v2/.nvmrc').Trim()
    $nodeVersion = & node --version
    if ($LASTEXITCODE -ne 0 -or $nodeVersion -ne "v$expectedNode") { throw "Use Node.js $expectedNode." }
    $goVersion = & go version
    if ($LASTEXITCODE -ne 0 -or $goVersion -notmatch 'go1\.27\.4\b') { throw 'Use the pinned Go 1.27.4 toolchain.' }
    Push-Location -LiteralPath (Join-Path $Root 'frontend-v2')
    try {
        Invoke-Step 'npm' @('ci', '--no-audit', '--no-fund')
        Invoke-Step 'npm' @('run', 'build')
    } finally { Pop-Location }

    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    Invoke-Step 'go' @('vet','./cmd/...','./internal/...')
    [IO.Directory]::CreateDirectory($tmp) | Out-Null
    $ld = "-s -w -X discoverypro/internal/licensing.EmbeddedVendorPublicKey=$key -X discoverypro/internal/licensing.EmbeddedLicenseServerURL=$LicenseServerUrl -X discoverypro/internal/licensing.EmbeddedEnforcement=1"
    Invoke-Step 'go' @('build','-buildvcs=false','-trimpath','-ldflags',$ld,'-o',(Join-Path $tmp 'Core-X.exe'),'./cmd/discoverypro')
    $assetBase = Join-Path $tmp 'frontend-v2'
    [IO.Directory]::CreateDirectory($assetBase) | Out-Null
    Copy-Item -LiteralPath (Join-Path $Root 'frontend-v2/dist') -Destination $assetBase -Recurse
    foreach ($name in @('START-CORE-X.cmd','README-PUBLIC.md','THIRD-PARTY-NOTICES.txt')) {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination (Join-Path $tmp $name)
    }
    if ($Lab) { Set-Content -LiteralPath (Join-Path $tmp 'QA-ONLY.txt') -Value 'Isolated test issuer. Do not distribute.' -Encoding UTF8 }

    $manifest = [ordered]@{
        product='Core-X'; version='2.0.2-rev28'; build_for=$id; license_policy='signed_6_calendar_month_trial';
        go=$goVersion; node=$nodeVersion; issuer_host=$issuer.Authority; files=[ordered]@{};
    }
    Get-ChildItem -LiteralPath $tmp -Recurse -File | Sort-Object FullName | ForEach-Object {
        $relative = $_.FullName.Substring($tmp.Length+1).Replace('\','/')
        if ($relative -match '(^|/)(node_modules|data|licensing)/|\.(db|sqlite|pem|key|log)$') { throw "Disallowed package entry: $relative" }
        $manifest.files[$relative] = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    }
    Set-Content -LiteralPath (Join-Path $tmp 'release-manifest.json') -Value ($manifest | ConvertTo-Json -Depth 4) -Encoding UTF8
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::CreateFromDirectory($tmp, $target)
    Get-FileHash -LiteralPath $target -Algorithm SHA256
} finally {
    $env:GOOS = $previousGoOS
    $env:GOARCH = $previousGoArch
    $env:CGO_ENABLED = $previousCGO
    if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Recurse -Force }
    Pop-Location
}
