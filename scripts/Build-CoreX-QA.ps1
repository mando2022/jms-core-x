[CmdletBinding()]
param(
    [string]$Destination,
    [ValidateSet('x64', 'x86')]
    [string]$Architecture = 'x64'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$Root = Split-Path -Parent $PSScriptRoot
$goArch = @{ x64 = 'amd64'; x86 = '386' }[$Architecture]
$id = "CoreX-JMS-REV28-Windows-$Architecture-QA-ONLY"
if (-not $Destination) { $Destination = Join-Path $Root 'release' }
[IO.Directory]::CreateDirectory($Destination) | Out-Null
$Destination = (Resolve-Path -LiteralPath $Destination).Path
$target = Join-Path $Destination "$id.zip"
if (Test-Path -LiteralPath $target) { throw "Output already exists: $target" }

function Invoke-Step([string]$Program, [string[]]$Arguments) {
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Program exited $LASTEXITCODE" }
}

$stage = Join-Path $Destination ('.stage-' + [Guid]::NewGuid().ToString('N'))
$previous = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
Push-Location -LiteralPath $Root
try {
    $goVersion = & go version
    if ($LASTEXITCODE -ne 0 -or $goVersion -notmatch '^go version go1\.27\.4\s') {
        throw 'Use Go 1.27.4.'
    }
    $expectedNode = (Get-Content -Raw -LiteralPath 'frontend-v2/.nvmrc').Trim()
    $nodeVersion = & node --version
    if ($LASTEXITCODE -ne 0 -or $nodeVersion -ne "v$expectedNode") {
        throw "Use Node.js $expectedNode."
    }

    Push-Location -LiteralPath (Join-Path $Root 'frontend-v2')
    try {
        Invoke-Step 'npm' @('ci', '--no-audit', '--no-fund')
        Invoke-Step 'npm' @('run', 'build')
    } finally { Pop-Location }

    $env:GOOS = 'windows'
    $env:GOARCH = $goArch
    $env:CGO_ENABLED = '0'
    Invoke-Step 'go' @('vet', './cmd/...', './internal/...')
    [IO.Directory]::CreateDirectory($stage) | Out-Null
    $exe = Join-Path $stage 'Core-X.exe'
    Invoke-Step 'go' @('build', '-buildvcs=false', '-trimpath', '-ldflags',
        '-s -w -X discoverypro/internal/licensing.EmbeddedQA=1', '-o', $exe, './cmd/discoverypro')
    if ($IsWindows) {
        $version = & $exe --version
        if ($LASTEXITCODE -ne 0 -or ($version -join ' ') -notmatch 'QA ONLY') {
            throw 'The executable did not identify itself as a QA build.'
        }
    }

    $assets = Join-Path $stage 'frontend-v2'
    [IO.Directory]::CreateDirectory($assets) | Out-Null
    Copy-Item -LiteralPath (Join-Path $Root 'frontend-v2/dist') -Destination $assets -Recurse
    foreach ($name in @('START-CORE-X-QA.cmd', 'README-QA.md', 'THIRD-PARTY-NOTICES.txt')) {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination (Join-Path $stage $name)
    }
    $manifest = [ordered]@{
        product = 'Core-X'; version = '2.0.2-rev28'; edition = 'loopback QA only'; architecture = $Architecture;
        license_enforcement = $false; go = $goVersion; node = $nodeVersion; files = [ordered]@{};
    }
    Get-ChildItem -LiteralPath $stage -Recurse -File | Sort-Object FullName | ForEach-Object {
        $rel = $_.FullName.Substring($stage.Length + 1).Replace('\', '/')
        if ($rel -match '(^|/)(node_modules|data|licensing|\.git)/|\.(db|sqlite|pem|key|log)$' -or $rel -match '(^|/)\.env(\.|$)') {
            throw "Disallowed package entry: $rel"
        }
        $manifest.files[$rel] = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    }
    Set-Content -LiteralPath (Join-Path $stage 'release-manifest.json') -Value ($manifest | ConvertTo-Json -Depth 4) -Encoding UTF8
    [IO.Compression.ZipFile]::CreateFromDirectory($stage, $target)
    Get-FileHash -LiteralPath $target -Algorithm SHA256
} finally {
    foreach ($var in $previous.Keys) { [Environment]::SetEnvironmentVariable($var, $previous[$var], 'Process') }
    if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
    Pop-Location
}
