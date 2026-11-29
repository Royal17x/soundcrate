param([string]$Destination = 'bin/tools')
$ErrorActionPreference = 'Stop'
Set-Location (Split-Path $PSScriptRoot -Parent)

function Get-VerifiedAsset($Url, $Path, $SHA256) {
    if ((Test-Path -LiteralPath $Path) -and (Get-FileHash -LiteralPath $Path).Hash -eq $SHA256) { return }
    & curl.exe -fLsS --retry 2 $Url -o $Path
    if ($LASTEXITCODE -ne 0 -or (Get-FileHash -LiteralPath $Path).Hash -ne $SHA256) {
        throw "Checksum or download failed for $Url"
    }
}

function Copy-VerifiedTool($Source, $Target) {
    if ((Test-Path -LiteralPath $Target) -and (Get-FileHash -LiteralPath $Source).Hash -eq (Get-FileHash -LiteralPath $Target).Hash) { return }
    Copy-Item -LiteralPath $Source -Destination $Target -Force
}

$cache = New-Item -ItemType Directory -Force '.local/release-cache'
$dest = New-Item -ItemType Directory -Force $Destination
$yt = Join-Path $cache.FullName 'yt-dlp.exe'
$ff = Join-Path $cache.FullName 'ffmpeg.zip'
$tag = 'autobuild-2026-11-29-12-41'
Get-VerifiedAsset 'https://github.com/yt-dlp/yt-dlp/releases/download/2026.11.23/yt-dlp.exe' $yt '622ed48023cac1daa52a3bf3a6ac38f03514de214b5f0fa069389fd0f6d17e5c'
Get-VerifiedAsset "https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases/download/$tag/ffmpeg-n8.1.3-1004-g8524289d26-win64-lgpl-shared-8.1.zip" $ff 'f20d214787c8032f8f5427e88363e4dec0eb9d41307f34c016a1c76ac466a8fe'
$expanded = Join-Path $cache.FullName 'ffmpeg'
Expand-Archive -LiteralPath $ff -DestinationPath $expanded -Force
$encoder = Get-ChildItem -LiteralPath $expanded -Recurse -File -Filter 'ffmpeg.exe' | Select-Object -First 1
if (!$encoder) { throw 'FFmpeg executable is missing from the pinned archive' }
foreach ($entry in Get-ChildItem -LiteralPath $encoder.DirectoryName -File) {
    if ($entry.Name -in @('ffmpeg.exe','ffprobe.exe') -or $entry.Extension -eq '.dll') {
        Copy-VerifiedTool $entry.FullName (Join-Path $dest.FullName $entry.Name)
    }
}
Copy-VerifiedTool $yt (Join-Path $dest.FullName 'yt-dlp.exe')
Copy-Item -LiteralPath (Join-Path $encoder.Directory.Parent.FullName 'LICENSE.txt') -Destination (Join-Path $dest.FullName 'FFmpeg-LICENSE.txt') -Force
$license = Join-Path $cache.FullName 'yt-dlp-LICENSE.txt'
Invoke-WebRequest -UseBasicParsing 'https://raw.githubusercontent.com/yt-dlp/yt-dlp/2026.11.23/LICENSE' -OutFile $license
Copy-Item -LiteralPath $license -Destination $dest.FullName -Force
