<#
.SYNOPSIS
  Install musechat from GitHub releases of Furtsy/musechat.
.DESCRIPTION
  Downloads the matching zip, verifies its SHA-256 against checksums.txt, and
  installs to $env:LOCALAPPDATA\Programs\musechat (override with -InstallDir).
  Pin a release with -Version v0.2.1 or $env:VERSION='v0.2.1', for example:
    $env:VERSION='v0.2.1'; irm https://raw.githubusercontent.com/Furtsy/musechat/main/scripts/install.ps1 | iex
  Does not edit PATH or the registry; it prints the command to do so.
  Full instructions: docs/install.md.
#>
[CmdletBinding()]
param(
  [string]$Version = $(if ($env:VERSION) { $env:VERSION } else { 'latest' }),
  [string]$InstallDir = $(if ($env:INSTALL_DIR) { $env:INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\musechat' })
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = 'Furtsy/musechat'

# 32-bit PowerShell on 64-bit Windows reports x86 here and the real CPU in ARCHITEW6432.
$cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
switch ($cpu) {
  'AMD64' { $arch = 'amd64' }
  'ARM64' { $arch = 'arm64' }
  default { throw "musechat install: unsupported architecture: $cpu" }
}

if ($Version -eq 'latest') {
  $base = "https://github.com/$repo/releases/latest/download"
} else {
  $tag = if ($Version.StartsWith('v')) { $Version } else { "v$Version" }
  $base = "https://github.com/$repo/releases/download/$tag"
}

$tmp = Join-Path ([IO.Path]::GetTempPath()) ("musechat-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
  Write-Host 'musechat install: downloading checksums.txt'
  $sumsFile = Join-Path $tmp 'checksums.txt'
  Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile $sumsFile

  $suffix = "_windows_$arch.zip"
  $line = Get-Content $sumsFile |
    Where-Object { $_ -match '^\S+\s+\S+' } |
    ForEach-Object { $p = $_ -split '\s+', 2; [pscustomobject]@{ Hash = $p[0]; Name = $p[1].Trim() } } |
    Where-Object { $_.Name.StartsWith('musechat_') -and $_.Name.EndsWith($suffix) } |
    Select-Object -First 1
  if (-not $line) { throw "musechat install: no windows/$arch archive listed in checksums.txt" }

  Write-Host "musechat install: downloading $($line.Name)"
  $zip = Join-Path $tmp $line.Name
  Invoke-WebRequest -UseBasicParsing -Uri "$base/$($line.Name)" -OutFile $zip

  $got = (Get-FileHash -Algorithm SHA256 -Path $zip).Hash.ToLowerInvariant()
  if ($got -ne $line.Hash.ToLowerInvariant()) {
    throw "musechat install: checksum mismatch for $($line.Name) (expected $($line.Hash), got $got); nothing installed"
  }
  Write-Host 'musechat install: checksum OK'

  $extract = Join-Path $tmp 'x'
  Expand-Archive -Path $zip -DestinationPath $extract
  $exe = Join-Path $extract 'musechat.exe'
  if (-not (Test-Path $exe)) { throw 'musechat install: musechat.exe not found in archive' }

  New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
  Copy-Item -Force $exe (Join-Path $InstallDir 'musechat.exe')
  Write-Host "musechat install: installed $(Join-Path $InstallDir 'musechat.exe')"

  $onPath = ($env:PATH -split ';') | Where-Object { $_.TrimEnd('\') -ieq $InstallDir.TrimEnd('\') }
  if (-not $onPath) {
    Write-Warning "$InstallDir is not on your PATH. To add it for your user, run:"
    $userPath = [Environment]::GetEnvironmentVariable('Path','User')
    if ([string]::IsNullOrEmpty($userPath)) {
      $newPath = $InstallDir
    } elseif ($userPath.EndsWith(';')) {
      $newPath = "$userPath$InstallDir"
    } else {
      $newPath = "$userPath;$InstallDir"
    }
    $quotedPath = $newPath.Replace("'", "''")
    Write-Host "  [Environment]::SetEnvironmentVariable('Path', '$quotedPath', 'User')"
  }
  & (Join-Path $InstallDir 'musechat.exe') --version
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
