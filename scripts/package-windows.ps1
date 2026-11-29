param([string]$OutputDirectory = 'bin/release')
$ErrorActionPreference = 'Stop'
Set-Location (Split-Path $PSScriptRoot -Parent)
$repo = (Get-Location).Path
$dest = New-Item -ItemType Directory -Force $OutputDirectory
& wails3 build
if ($LASTEXITCODE -ne 0) { throw 'Wails build failed' }
& "$PSScriptRoot/fetch-tools.ps1" -Destination 'bin/tools'
& wails3 generate webview2bootstrapper -dir build/windows/nsis
if ($LASTEXITCODE -ne 0) { throw 'WebView2 bootstrapper generation failed' }

$nsis = Get-Command makensis.exe -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Source
if (!$nsis) { $nsis = Join-Path ${env:ProgramFiles(x86)} 'NSIS/Bin/makensis.exe' }
if (!(Test-Path -LiteralPath $nsis)) { throw 'NSIS is required. Install NSIS and add it to PATH.' }
$setup = Join-Path $dest.FullName 'SoundCrate-Setup.exe'
$application = (Resolve-Path -LiteralPath 'bin/soundcrate.exe').Path
$tools = (Resolve-Path -LiteralPath 'bin/tools').Path
Push-Location 'build/windows/nsis'
try {
    & $nsis '/INPUTCHARSET' 'UTF8' '/DWAILS_INSTALL_SCOPE=user' '/DREQUEST_EXECUTION_LEVEL=user' "/DARG_WAILS_AMD64_BINARY=$application" "/DSOUNDCRATE_TOOLS=$tools" "/DSOUNDCRATE_SETUP=$setup" 'project.nsi'
    if ($LASTEXITCODE -ne 0) { throw 'NSIS package build failed' }
} finally { Pop-Location }

Add-Type -AssemblyName System.IO.Compression.FileSystem
$portable = Join-Path $repo 'bin/SoundCrate'
New-Item -ItemType Directory -Force $portable | Out-Null
Copy-Item -LiteralPath 'bin/soundcrate.exe' -Destination (Join-Path $portable 'SoundCrate.exe') -Force
Copy-Item -LiteralPath 'THIRD_PARTY_NOTICES.md','LICENSE' -Destination $portable -Force
$toolDest = New-Item -ItemType Directory -Force (Join-Path $portable 'tools')
Get-ChildItem -LiteralPath 'bin/tools' -File | Copy-Item -Destination $toolDest.FullName -Force
$archive = Join-Path $dest.FullName 'SoundCrate-Portable.zip'
if (Test-Path -LiteralPath $archive) { Remove-Item -LiteralPath $archive }
[IO.Compression.ZipFile]::CreateFromDirectory($portable,$archive,[IO.Compression.CompressionLevel]::Optimal,$true)
Get-FileHash -LiteralPath $setup,$archive -Algorithm SHA256
