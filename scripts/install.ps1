[CmdletBinding()]
param(
    [string]$Repository = $env:DUALMETER_RELEASE_REPOSITORY,
    [string]$Version = $env:DUALMETER_VERSION,
    [string]$ConfigPath = $env:DUALMETER_CONFIG_PATH,
    [switch]$Uninstall
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$defaultRepository = '__DUALMETER_GITHUB_REPOSITORY__'
if ([string]::IsNullOrWhiteSpace($Repository)) {
    $Repository = $defaultRepository
}
if ($Repository -eq $defaultRepository) {
    throw 'GitHub Releases has not been configured for this source tree. Set DUALMETER_RELEASE_REPOSITORY=OWNER/REPOSITORY after the public repository is created.'
}
if ($Repository -notmatch '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$') {
    throw 'DUALMETER_RELEASE_REPOSITORY must be OWNER/REPOSITORY.'
}
if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = 'latest'
}
if ([string]::IsNullOrWhiteSpace($ConfigPath)) {
    $ConfigPath = Join-Path ([Environment]::GetFolderPath('ApplicationData')) 'dualmeter\config.json'
}

switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()) {
    'x64' { $architecture = 'amd64' }
    'arm64' { $architecture = 'arm64' }
    default { throw "Unsupported processor architecture: $([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture)" }
}

$asset = "dualmeter-windows-$architecture.exe"
if ($Version -eq 'latest') {
    $releaseUrl = "https://github.com/$Repository/releases/latest/download"
} else {
    if (-not $Version.StartsWith('v')) {
        $Version = "v$Version"
    }
    $releaseUrl = "https://github.com/$Repository/releases/download/$Version"
}

$temporaryDirectory = Join-Path ([System.IO.Path]::GetTempPath()) ("dualmeter-install-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $temporaryDirectory | Out-Null
try {
    $checksumsPath = Join-Path $temporaryDirectory 'checksums.txt'
    $assetPath = Join-Path $temporaryDirectory $asset
    Invoke-WebRequest -Uri "$releaseUrl/checksums.txt" -OutFile $checksumsPath
    Invoke-WebRequest -Uri "$releaseUrl/$asset" -OutFile $assetPath

    $entry = Get-Content -LiteralPath $checksumsPath | Where-Object {
        $_ -match ("^(?<hash>[A-Fa-f0-9]{64})\s+\*?" + [regex]::Escape($asset) + '$')
    } | Select-Object -First 1
    if ($null -eq $entry) {
        throw "checksums.txt does not contain a valid SHA-256 for $asset."
    }
    $null = $entry -match ("^(?<hash>[A-Fa-f0-9]{64})\s+\*?" + [regex]::Escape($asset) + '$')
    $expectedChecksum = $matches['hash'].ToLowerInvariant()
    $actualChecksum = (Get-FileHash -LiteralPath $assetPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actualChecksum -ne $expectedChecksum) {
        throw "SHA-256 verification failed for $asset."
    }

    if ($Uninstall) {
        & $assetPath service uninstall --config $ConfigPath --apply
        Write-Host "Removed the managed bridge. Private configuration remains at $ConfigPath."
        exit 0
    }

    if (-not (Test-Path -LiteralPath $ConfigPath -PathType Leaf)) {
        & $assetPath --init --config $ConfigPath
    } else {
        Write-Host "Using existing private configuration at $ConfigPath"
    }
    & $assetPath service install --config $ConfigPath --apply
    Write-Host "DualMeter is installed. Configure the display with this bridge's LAN URL and the access_token stored in $ConfigPath."
}
finally {
    Remove-Item -LiteralPath $temporaryDirectory -Recurse -Force -ErrorAction SilentlyContinue
}
