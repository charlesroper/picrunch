$ErrorActionPreference = 'Stop'

$DownloadBase = if ($env:PICRUNCH_DOWNLOAD_BASE) { $env:PICRUNCH_DOWNLOAD_BASE.TrimEnd('/') } else { 'https://github.com/charlesroper/picrunch/releases' }
$InstallDir = if ($env:PICRUNCH_INSTALL_DIR) { $env:PICRUNCH_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\picrunch' }
$InstallDir = $InstallDir.TrimEnd('\', '/')
$Version = if ($env:PICRUNCH_VERSION) { $env:PICRUNCH_VERSION } else { 'latest' }

$rawArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
switch ($rawArch.ToUpperInvariant()) {
    'AMD64' { $Arch = 'amd64' }
    'X64'   { $Arch = 'amd64' }
    default { throw "picrunch install: unsupported architecture: $rawArch" }
}

if ($Version -eq 'latest') {
    $UrlPrefix = "$DownloadBase/latest/download"
    $Asset = $null
} else {
    $Ver = $Version.TrimStart('v')
    $Tag = "v$Ver"
    $UrlPrefix = "$DownloadBase/download/$Tag"
    $Asset = "picrunch_${Ver}_windows_${Arch}.zip"
}

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("picrunch-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $TmpDir | Out-Null

try {
    $ChecksumsPath = Join-Path $TmpDir 'checksums.txt'
    Invoke-WebRequest -Uri "$UrlPrefix/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing

    $ExpectedHash = $null
    $Pattern = "^picrunch_[^/\\]+_windows_${Arch}\.zip$"
    foreach ($line in Get-Content -Path $ChecksumsPath) {
        if ($line -match '^\s*([0-9a-fA-F]{64})\s+\*?(\S+)\s*$') {
            $hash = $Matches[1].ToLowerInvariant()
            $name = $Matches[2]
            if ($Asset) {
                if ($name -eq $Asset) {
                    $ExpectedHash = $hash
                    break
                }
            } elseif ($name -match $Pattern) {
                $ExpectedHash = $hash
                $Asset = $name
                break
            }
        }
    }

    if (-not $ExpectedHash -or -not $Asset) {
        throw "picrunch install: no checksum entry found for windows/$Arch in checksums.txt"
    }

    $ArchivePath = Join-Path $TmpDir $Asset
    Invoke-WebRequest -Uri "$UrlPrefix/$Asset" -OutFile $ArchivePath -UseBasicParsing

    $ActualHash = (Get-FileHash -Path $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualHash -ne $ExpectedHash) {
        throw "picrunch install: SHA-256 mismatch for $Asset (expected $ExpectedHash, got $ActualHash)"
    }

    $ExtractDir = Join-Path $TmpDir 'extract'
    Expand-Archive -Path $ArchivePath -DestinationPath $ExtractDir -Force

    $SourceBin = Join-Path $ExtractDir 'picrunch.exe'
    if (-not (Test-Path -Path $SourceBin -PathType Leaf)) {
        throw "picrunch install: picrunch.exe not found in $Asset"
    }

    if (-not (Test-Path -Path $InstallDir -PathType Container)) {
        New-Item -ItemType Directory -Path $InstallDir | Out-Null
    }
    $DestBin = Join-Path $InstallDir 'picrunch.exe'
    Copy-Item -Path $SourceBin -Destination $DestBin -Force

    Write-Output "Installed picrunch to $DestBin"

    $NormalizedInstallDir = $InstallDir.TrimEnd('\', '/').ToLowerInvariant()
    $InPath = $false
    foreach ($entry in ($env:PATH -split ';')) {
        if ($entry -and $entry.TrimEnd('\', '/').ToLowerInvariant() -eq $NormalizedInstallDir) {
            $InPath = $true
            break
        }
    }
    if (-not $InPath) {
        Write-Output "Add $InstallDir to your PATH: `$env:PATH = `"$InstallDir;`$env:PATH`""
    }
} finally {
    if (Test-Path -Path $TmpDir) {
        Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
