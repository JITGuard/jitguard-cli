#Requires -Version 5.1
<#
.SYNOPSIS
Installs the jitguard CLI from a GitHub Release after verifying the release
checksum signature (GPG) and the archive checksum.

.DESCRIPTION
Detects the OS and architecture, downloads the matching release archive,
verifies the GPG signature on SHA256SUMS with the published release signing key,
verifies the archive SHA-256 checksum, installs jitguard and adds it to PATH.
Works on Windows PowerShell 5.1+ and PowerShell 7 on Windows, macOS and Linux.

.PARAMETER Version
Release tag or version to install (default: latest).

.PARAMETER InstallDir
Installation directory (default: %LOCALAPPDATA%\JITGuard\bin on Windows,
$HOME/.local/bin elsewhere).

.PARAMETER BaseUrl
Release base URL override.

.PARAMETER SigningFingerprint
Optional expected GPG signing key fingerprint.

.PARAMETER NoPathUpdate
Do not modify PATH.

.PARAMETER Help
Show this help.
#>
[CmdletBinding()]
param(
  [string]$Version = '',
  [string]$InstallDir = '',
  [string]$BaseUrl = '',
  [string]$SigningFingerprint = '',
  [switch]$NoPathUpdate,
  [switch]$Help
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$script:signingKeyAsset = 'jitguard-cli-signing-key.asc'
$script:archiveTemplate = 'jitguard_${version}_${os}_${arch}.zip'
$script:checksumTemplate = 'jitguard_${version}_SHA256SUMS'
$script:versionPattern = '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?([+][0-9A-Za-z.-]+)?$'
$script:defaultBaseUrl = 'https://github.com/JITGuard/jitguard-cli/releases'

function Show-Usage {
  @'
Usage: install.ps1 [-Version <version>] [-InstallDir <directory>] [-BaseUrl <url>]
                   [-SigningFingerprint <fingerprint>] [-NoPathUpdate]

Downloads the matching jitguard release archive from GitHub Releases, verifies
the GPG signature on SHA256SUMS with the published release signing key, verifies
the archive SHA-256 checksum, installs jitguard and updates PATH.

Environment:
  JITGUARD_INSTALL_VERSION             Default version to install
  JITGUARD_INSTALL_DIR                 Default installation directory
  JITGUARD_INSTALL_NO_PATH_UPDATE=1    Do not modify PATH
  JITGUARD_INSTALL_SIGNING_FINGERPRINT Optional expected GPG fingerprint
  JITGUARD_INSTALL_BASE_URL            Release base URL override

Requirements: PowerShell 5.1+, GnuPG (gpg) on PATH, and internet access to
GitHub Releases.
'@ | Write-Host
}

if ($Help) {
  Show-Usage
  exit 0
}

$script:tempDir = $null
$script:gnupgHome = $null
$script:oldGnuPgHome = $null
$script:oldGnuPgHomeSet = $false

function Invoke-Cleanup {
  if ($script:gnupgHome -and (Get-Command gpgconf -ErrorAction SilentlyContinue)) {
    try {
      & gpgconf --homedir $script:gnupgHome --kill all *> $null
    } catch {
      # Best-effort agent cleanup.
    }
  }
  if ($script:tempDir -and (Test-Path -LiteralPath $script:tempDir)) {
    Remove-Item -LiteralPath $script:tempDir -Recurse -Force -ErrorAction SilentlyContinue
  }
  if ($script:oldGnuPgHomeSet) {
    $env:GNUPGHOME = $script:oldGnuPgHome
  } else {
    Remove-Item Env:GNUPGHOME -ErrorAction SilentlyContinue
  }
}

function Expand-ReleaseTemplate {
  param(
    [Parameter(Mandatory = $true)][string]$Template,
    [Parameter(Mandatory = $true)][string]$Version,
    [string]$Os = '',
    [string]$Arch = ''
  )
  return $Template.Replace('${version}', $Version).Replace('${os}', $Os).Replace('${arch}', $Arch)
}

function Get-OsName {
  $override = [Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_OS')
  if (-not [string]::IsNullOrWhiteSpace($override)) {
    switch ($override.Trim().ToLowerInvariant()) {
      'windows' { return 'windows' }
      'linux' { return 'linux' }
      'darwin' { return 'darwin' }
      'macos' { return 'darwin' }
      default { throw "unsupported operating system '$override'; supported: windows, linux, darwin" }
    }
  }
  try {
    if ([System.Runtime.InteropServices.RuntimeInformation]::IsOSPlatform([System.Runtime.InteropServices.OSPlatform]::Windows)) { return 'windows' }
    if ([System.Runtime.InteropServices.RuntimeInformation]::IsOSPlatform([System.Runtime.InteropServices.OSPlatform]::Linux)) { return 'linux' }
    if ([System.Runtime.InteropServices.RuntimeInformation]::IsOSPlatform([System.Runtime.InteropServices.OSPlatform]::OSX)) { return 'darwin' }
  } catch {
    if ($env:OS -eq 'Windows_NT') { return 'windows' }
  }
  throw 'unsupported operating system; this installer supports Windows, macOS and Linux'
}

function Get-ArchName {
  $override = [Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_ARCH')
  $raw = $override
  if ([string]::IsNullOrWhiteSpace($raw)) {
    try {
      $raw = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
    } catch {
      $raw = $env:PROCESSOR_ARCHITECTURE
    }
  }
  switch ($raw.Trim().ToUpperInvariant()) {
    'AMD64' { return 'amd64' }
    'X64' { return 'amd64' }
    'X86_64' { return 'amd64' }
    'ARM64' { return 'arm64' }
    'AARCH64' { return 'arm64' }
    default { throw "unsupported architecture '$raw'; supported architectures are amd64 and arm64" }
  }
}

function Assert-SafeInstallDir {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$Os
  )
  if ([string]::IsNullOrWhiteSpace($Path)) {
    throw 'invalid installation directory: empty path'
  }
  if ($Path -match '[\x00-\x1f\x7f]') {
    throw "invalid installation directory '${Path}': control characters are not allowed"
  }
  if ($Path.StartsWith('-')) {
    throw "invalid installation directory '${Path}': must not start with '-'"
  }
  if ($Os -eq 'windows') {
    if ($Path -match '[<>"|?*%;]') {
      throw "invalid installation directory '${Path}': contains unsupported characters"
    }
  } elseif ($Path -match '["$`*?\[\]:;]') {
    throw "invalid installation directory '${Path}': contains unsupported characters"
  }
}

function ConvertTo-ShSingleQuoted {
  param([Parameter(Mandatory = $true)][string]$Value)
  return "'" + $Value.Replace("'", "'\''") + "'"
}

function ConvertTo-FishSingleQuoted {
  param([Parameter(Mandatory = $true)][string]$Value)
  $escaped = $Value.Replace('\', '\\').Replace("'", "\'")
  return "'" + $escaped + "'"
}

function Get-ShellName {
  $shell = [Environment]::GetEnvironmentVariable('SHELL')
  if ([string]::IsNullOrWhiteSpace($shell)) {
    return ''
  }
  return [System.IO.Path]::GetFileName($shell).ToLowerInvariant()
}

function Get-ShellProfileSpecs {
  param([Parameter(Mandatory = $true)][string]$HomeDir)
  $specs = @()
  switch (Get-ShellName) {
    'zsh' {
      $specs += [pscustomobject]@{ Path = (Join-Path $HomeDir '.zprofile'); Kind = 'sh' }
      $zshrc = Join-Path $HomeDir '.zshrc'
      if (Test-Path -LiteralPath $zshrc) {
        $specs += [pscustomobject]@{ Path = $zshrc; Kind = 'sh' }
      }
    }
    'bash' {
      $specs += [pscustomobject]@{ Path = (Join-Path $HomeDir '.profile'); Kind = 'sh' }
      foreach ($name in @('.bashrc', '.bash_profile')) {
        $candidate = Join-Path $HomeDir $name
        if (Test-Path -LiteralPath $candidate) {
          $specs += [pscustomobject]@{ Path = $candidate; Kind = 'sh' }
        }
      }
    }
    'fish' {
      $fishPath = Join-Path (Join-Path (Join-Path $HomeDir '.config') 'fish') 'config.fish'
      $specs += [pscustomobject]@{ Path = $fishPath; Kind = 'fish' }
    }
    default {
      $specs += [pscustomobject]@{ Path = (Join-Path $HomeDir '.profile'); Kind = 'sh' }
    }
  }
  return $specs
}

function Format-ProfileDisplay {
  param(
    [Parameter(Mandatory = $true)][string]$Path,
    [Parameter(Mandatory = $true)][string]$HomeDir
  )
  $separator = [System.IO.Path]::DirectorySeparatorChar
  $prefix = $HomeDir.TrimEnd([char[]]@('\', '/')) + $separator
  if ($Path.StartsWith($prefix, [System.StringComparison]::Ordinal)) {
    $relative = $Path.Substring($prefix.Length).Replace('\', '/')
    return '~/' + $relative
  }
  return $Path
}

function Get-UnixPathSnippet {
  param(
    [Parameter(Mandatory = $true)][string]$InstallDir,
    [Parameter(Mandatory = $true)][string]$ShellName
  )
  if ($ShellName -eq 'fish') {
    return 'set -gx PATH ' + (ConvertTo-FishSingleQuoted $InstallDir) + ' $PATH'
  }
  return 'export PATH=' + (ConvertTo-ShSingleQuoted $InstallDir) + ':$PATH'
}

function Get-ReleaseFile {
  param(
    [Parameter(Mandatory = $true)][string]$Uri,
    [Parameter(Mandatory = $true)][string]$OutFile
  )
  $params = @{
    Uri         = $Uri
    OutFile     = $OutFile
    ErrorAction = 'Stop'
  }
  if ($PSVersionTable.PSVersion.Major -lt 6) {
    $params['UseBasicParsing'] = $true
  }
  try {
    Invoke-WebRequest @params
  } catch {
    throw "failed to download ${Uri}: $($_.Exception.Message)"
  }
}

function Get-FinalUri {
  param([Parameter(Mandatory = $true)][string]$Uri)
  $params = @{
    Uri                = $Uri
    MaximumRedirection = 10
    ErrorAction        = 'Stop'
  }
  if ($PSVersionTable.PSVersion.Major -lt 6) {
    $params['UseBasicParsing'] = $true
  }
  try {
    $response = Invoke-WebRequest @params
  } catch {
    throw "failed to resolve ${Uri}: $($_.Exception.Message)"
  }
  if ($response.BaseResponse) {
    $base = $response.BaseResponse
    if ($base.PSObject.Properties['ResponseUri'] -and $base.ResponseUri) {
      return $base.ResponseUri.AbsoluteUri
    }
    if ($base.PSObject.Properties['RequestMessage'] -and $base.RequestMessage -and $base.RequestMessage.RequestUri) {
      return $base.RequestMessage.RequestUri.AbsoluteUri
    }
  }
  throw "failed to resolve the final URL for ${Uri}"
}

function Invoke-NativeContinue {
  param([Parameter(Mandatory = $true)][scriptblock]$Command)
  $previousPreference = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'
  try {
    & $Command
  } finally {
    $ErrorActionPreference = $previousPreference
  }
}

function Resolve-ReleaseVersion {
  param(
    [string]$RequestedVersion,
    [Parameter(Mandatory = $true)][string]$BaseUrl
  )
  $tag = ''
  if (-not [string]::IsNullOrWhiteSpace($RequestedVersion)) {
    $tag = $RequestedVersion.Trim()
  } else {
    $finalUri = (Get-FinalUri -Uri "${BaseUrl}/latest").TrimEnd('/')
    $tag = ($finalUri -split '/')[-1]
  }
  if (-not $tag.StartsWith('v')) {
    $tag = "v$tag"
  }
  $normalized = $tag.Substring(1)
  if ($normalized -notmatch $script:versionPattern) {
    throw "invalid release version '$normalized'"
  }
  return [pscustomobject]@{ Version = $normalized; Tag = "v$normalized" }
}

function Get-ReleaseAssets {
  param(
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][string]$Os,
    [Parameter(Mandatory = $true)][string]$Arch
  )
  $archiveFile = Expand-ReleaseTemplate -Template $script:archiveTemplate -Version $Version -Os $Os -Arch $Arch
  $checksumFile = Expand-ReleaseTemplate -Template $script:checksumTemplate -Version $Version
  $binaryName = 'jitguard'
  if ($Os -eq 'windows') {
    $binaryName = 'jitguard.exe'
  }
  return [pscustomobject]@{
    ArchiveFile   = $archiveFile
    ChecksumFile  = $checksumFile
    SignatureFile = "${checksumFile}.sig"
    PublicKeyFile = $script:signingKeyAsset
    BinaryName    = $binaryName
  }
}

function Test-ChecksumSignature {
  param(
    [Parameter(Mandatory = $true)][string]$SignaturePath,
    [Parameter(Mandatory = $true)][string]$ChecksumPath,
    [Parameter(Mandatory = $true)][string]$ChecksumFile,
    [Parameter(Mandatory = $true)][string]$PublicKeyPath,
    [Parameter(Mandatory = $true)][string]$PublicKeyFile,
    [string]$ExpectedFingerprint
  )
  $importErrorFile = Join-Path $script:tempDir 'gpg.import.stderr'
  Invoke-NativeContinue { & gpg --batch --quiet --import $PublicKeyPath 1> $null 2> $importErrorFile }
  if ($LASTEXITCODE -ne 0) {
    $importError = ''
    if (Test-Path -LiteralPath $importErrorFile) {
      $importError = Get-Content -LiteralPath $importErrorFile -Raw
    }
    throw "failed to import the release signing key from ${PublicKeyFile}: $($importError.Trim())"
  }

  $statusFile = Join-Path $script:tempDir 'gpg.status'
  $errorFile = Join-Path $script:tempDir 'gpg.stderr'
  Invoke-NativeContinue { & gpg --batch --quiet --status-fd 1 --verify $SignaturePath $ChecksumPath 1> $statusFile 2> $errorFile }
  $verifyExit = $LASTEXITCODE
  $status = ''
  if (Test-Path -LiteralPath $statusFile) {
    $status = Get-Content -LiteralPath $statusFile -Raw
    if ($null -eq $status) { $status = '' }
  }
  if ($verifyExit -ne 0 -or $status -notmatch '(?m)^\[GNUPG:\] VALIDSIG ') {
    $gpgError = ''
    if (Test-Path -LiteralPath $errorFile) {
      $gpgError = Get-Content -LiteralPath $errorFile -Raw
    }
    if ($gpgError) {
      [Console]::Error.WriteLine($gpgError.TrimEnd())
    }
    throw "GPG signature verification failed for ${ChecksumFile}"
  }
  $validMatches = [regex]::Matches($status, '(?m)^\[GNUPG:\] VALIDSIG (\S+)(.*)$')
  if ($validMatches.Count -ne 1) {
    throw "expected exactly one valid GPG signature for ${ChecksumFile}, found $($validMatches.Count)"
  }
  $validMatch = $validMatches[0]
  $validFingerprint = $validMatch.Groups[1].Value.ToUpperInvariant()
  $validTokens = ($validMatch.Groups[0].Value -split '\s+')
  $primaryFingerprint = $validTokens[$validTokens.Length - 1].ToUpperInvariant()
  if (-not [string]::IsNullOrWhiteSpace($ExpectedFingerprint)) {
    $expected = ($ExpectedFingerprint -replace '\s', '').ToUpperInvariant()
    if ($expected.StartsWith('0X')) {
      $expected = $expected.Substring(2)
    }
    if ([string]::IsNullOrWhiteSpace($expected)) {
      throw 'expected signing fingerprint is empty'
    }
    if ($validFingerprint -ne $expected -and $primaryFingerprint -ne $expected) {
      throw "signing key fingerprint mismatch: expected ${expected}, got ${validFingerprint}"
    }
  }
}

function Test-ArchiveChecksum {
  param(
    [Parameter(Mandatory = $true)][string]$ChecksumPath,
    [Parameter(Mandatory = $true)][string]$ChecksumFile,
    [Parameter(Mandatory = $true)][string]$ArchivePath,
    [Parameter(Mandatory = $true)][string]$ArchiveFile
  )
  $actualHash = (Get-FileHash -LiteralPath $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
  $checksumMatches = @()
  foreach ($line in (Get-Content -LiteralPath $ChecksumPath)) {
    $trimmed = $line.Trim()
    if ($trimmed.Length -eq 0) {
      continue
    }
    $fields = $trimmed -split '\s+'
    if ($fields.Count -ne 2) {
      throw "malformed checksum line '$line' in ${ChecksumFile}"
    }
    $name = $fields[1].TrimStart('*')
    if ($name -eq $ArchiveFile) {
      $checksumMatches += $fields[0].ToLowerInvariant()
    }
  }
  if ($checksumMatches.Count -ne 1) {
    throw "expected exactly one checksum entry for ${ArchiveFile} in ${ChecksumFile}, found $($checksumMatches.Count)"
  }
  $expectedHash = $checksumMatches[0]
  if ($expectedHash -notmatch '^[0-9a-f]{64}$') {
    throw "invalid SHA-256 digest for ${ArchiveFile} in ${ChecksumFile}"
  }
  if ($actualHash -ne $expectedHash) {
    throw "checksum mismatch for ${ArchiveFile}: expected ${expectedHash}, got ${actualHash}"
  }
}

function Install-ReleaseBinary {
  param(
    [Parameter(Mandatory = $true)][string]$ArchivePath,
    [Parameter(Mandatory = $true)][string]$ArchiveFile,
    [Parameter(Mandatory = $true)][string]$BinaryName,
    [Parameter(Mandatory = $true)][string]$InstallDir,
    [Parameter(Mandatory = $true)][string]$Os
  )
  $extractDir = Join-Path $script:tempDir 'extract'
  Expand-Archive -LiteralPath $ArchivePath -DestinationPath $extractDir -Force
  $extractedPath = Join-Path $extractDir $BinaryName
  if (-not (Test-Path -LiteralPath $extractedPath -PathType Leaf)) {
    throw "archive ${ArchiveFile} does not contain ${BinaryName}"
  }
  if ((Get-Item -LiteralPath $extractedPath).Length -le 0) {
    throw "extracted ${BinaryName} binary is empty"
  }
  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  $installedPath = Join-Path $InstallDir $BinaryName
  $stagedPath = Join-Path $InstallDir (".${BinaryName}.install.$PID")
  Copy-Item -LiteralPath $extractedPath -Destination $stagedPath -Force
  if ($Os -ne 'windows') {
    Invoke-NativeContinue { & chmod 0755 $stagedPath }
    if ($LASTEXITCODE -ne 0) {
      Remove-Item -LiteralPath $stagedPath -Force -ErrorAction SilentlyContinue
      throw "failed to make staged jitguard executable"
    }
  }
  Move-Item -LiteralPath $stagedPath -Destination $installedPath -Force
  return $installedPath
}

function Get-UserPathRegistration {
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
  if ($null -eq $key) {
    return [pscustomobject]@{ Value = $null; Kind = [Microsoft.Win32.RegistryValueKind]::ExpandString }
  }
  try {
    $value = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
    if ($null -ne $value) {
      $kind = $key.GetValueKind('Path')
    }
    return [pscustomobject]@{ Value = $value; Kind = $kind }
  } finally {
    $key.Close()
  }
}

function Set-UserPathRegistration {
  param(
    [Parameter(Mandatory = $true)][string]$Value,
    [Parameter(Mandatory = $true)][Microsoft.Win32.RegistryValueKind]$Kind
  )
  $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
  try {
    $key.SetValue('Path', $Value, $Kind)
  } finally {
    $key.Close()
  }
}

function Update-WindowsUserPath {
  param(
    [Parameter(Mandatory = $true)][string]$InstallDir,
    [Parameter(Mandatory = $true)][bool]$SkipPathUpdate
  )
  $processPath = [Environment]::GetEnvironmentVariable('Path', 'Process')
  $processEntries = @()
  if (-not [string]::IsNullOrWhiteSpace($processPath)) {
    $processEntries = @($processPath -split ';' | Where-Object { $_ -ne '' })
  }
  if ($processEntries -contains $InstallDir) {
    return
  }
  if ($SkipPathUpdate) {
    Write-Host "Note: $InstallDir is not on your PATH. Add it to your PATH to run jitguard."
    return
  }
  $registration = Get-UserPathRegistration
  $userEntries = @()
  $rawUserPath = [string]$registration.Value
  if (-not [string]::IsNullOrWhiteSpace($rawUserPath)) {
    $userEntries = @($rawUserPath -split ';' | Where-Object { $_ -ne '' })
  }
  $changed = $false
  if ($userEntries -notcontains $InstallDir) {
    $newUserPath = if ($userEntries.Count -eq 0) { $InstallDir } else { ($userEntries + $InstallDir) -join ';' }
    [Environment]::SetEnvironmentVariable('Path', $newUserPath, 'User')
    Set-UserPathRegistration -Value $newUserPath -Kind $registration.Kind
    $changed = $true
  }
  if ([string]::IsNullOrWhiteSpace($processPath)) {
    $env:PATH = $InstallDir
  } else {
    $env:PATH = "$InstallDir;$processPath"
  }
  if ($changed) {
    Write-Host "Added $InstallDir to your user PATH. Open a new terminal to use jitguard."
  }
}

function Update-UnixPath {
  param(
    [Parameter(Mandatory = $true)][string]$InstallDir,
    [Parameter(Mandatory = $true)][bool]$SkipPathUpdate
  )
  $pathEntries = @()
  if (-not [string]::IsNullOrWhiteSpace($env:PATH)) {
    $pathEntries = @($env:PATH -split ':')
  }
  if ($pathEntries -contains $InstallDir) {
    return
  }
  $shellName = Get-ShellName
  $pathLine = Get-UnixPathSnippet -InstallDir $InstallDir -ShellName $shellName
  if ($SkipPathUpdate -or [string]::IsNullOrWhiteSpace($env:HOME)) {
    Write-Host "Note: $InstallDir is not on your PATH. Add it with: $pathLine"
    return
  }
  $homeDir = $env:HOME
  $specs = @(Get-ShellProfileSpecs -HomeDir $homeDir)
  $added = @()
  $present = @()
  foreach ($spec in $specs) {
    $profilePath = [string]$spec.Path
    $profileLine = Get-UnixPathSnippet -InstallDir $InstallDir -ShellName ([string]$spec.Kind)
    $existing = @()
    if (Test-Path -LiteralPath $profilePath) {
      $existing = @(Get-Content -LiteralPath $profilePath)
    }
    $display = Format-ProfileDisplay -Path $profilePath -HomeDir $homeDir
    if ($existing -contains $profileLine) {
      $present += $display
      continue
    }
    $parent = Split-Path -Parent $profilePath
    if ($parent -and -not (Test-Path -LiteralPath $parent)) {
      New-Item -ItemType Directory -Path $parent -Force | Out-Null
    }
    $block = @('# Added by jitguard installer', $profileLine)
    Add-Content -LiteralPath $profilePath -Value $block
    $added += $display
  }
  if ($added.Count -gt 0) {
    Write-Host "Added $InstallDir to your PATH in $($added -join ', '). Open a new shell or run: $pathLine"
  } elseif ($present.Count -gt 0) {
    Write-Host "$InstallDir is already configured on PATH in $($present -join ', '). Open a new shell or run: $pathLine"
  } else {
    Write-Host "Note: $InstallDir is not on your PATH and your shell profile could not be updated. Add it with: $pathLine"
  }
}

function Invoke-Installer {
  if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = [Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_VERSION')
    if ([string]::IsNullOrWhiteSpace($Version)) {
      $Version = [Environment]::GetEnvironmentVariable('JITGUARD_VERSION')
    }
  }
  if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    $InstallDir = [Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_DIR')
  }
  if ([string]::IsNullOrWhiteSpace($BaseUrl)) {
    $BaseUrl = [Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_BASE_URL')
  }
  if ([string]::IsNullOrWhiteSpace($BaseUrl)) {
    $BaseUrl = $script:defaultBaseUrl
  }
  if ([string]::IsNullOrWhiteSpace($SigningFingerprint)) {
    $SigningFingerprint = [Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_SIGNING_FINGERPRINT')
  }
  $BaseUrl = $BaseUrl.Trim().TrimEnd('/')

  if (-not (Get-Command gpg -ErrorAction SilentlyContinue)) {
    throw "required command 'gpg' not found; install GnuPG (Gpg4win on Windows) and retry"
  }
  if (-not (Get-Command Expand-Archive -ErrorAction SilentlyContinue)) {
    throw "required PowerShell command 'Expand-Archive' not found"
  }
  $ProgressPreference = 'SilentlyContinue'
  try {
    [System.Net.ServicePointManager]::SecurityProtocol = [System.Net.ServicePointManager]::SecurityProtocol -bor [System.Net.SecurityProtocolType]::Tls12
  } catch {
    # Older or newer runtimes may not allow changing the default protocol.
  }

  $Os = Get-OsName
  $Arch = Get-ArchName

  if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    if ($Os -eq 'windows') {
      $localAppData = [Environment]::GetEnvironmentVariable('LOCALAPPDATA')
      if ([string]::IsNullOrWhiteSpace($localAppData)) {
        $localAppData = Join-Path $HOME 'AppData\Local'
      }
      $InstallDir = Join-Path $localAppData 'JITGuard\bin'
    } else {
      if ([string]::IsNullOrWhiteSpace($env:HOME)) {
        throw 'HOME is not set; pass -InstallDir or set JITGUARD_INSTALL_DIR'
      }
      if (([Environment]::UserName -eq 'root') -and (Test-Path -LiteralPath '/usr/local/bin')) {
        $InstallDir = '/usr/local/bin'
      } else {
        $InstallDir = Join-Path $env:HOME '.local/bin'
      }
    }
  }
  Assert-SafeInstallDir -Path $InstallDir -Os $Os

  $release = Resolve-ReleaseVersion -RequestedVersion $Version -BaseUrl $BaseUrl
  $Version = $release.Version
  $tag = $release.Tag

  $assets = Get-ReleaseAssets -Version $Version -Os $Os -Arch $Arch
  $script:tempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("jitguard-install-" + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $script:tempDir -Force | Out-Null
  $script:gnupgHome = Join-Path $script:tempDir 'gnupg'
  New-Item -ItemType Directory -Path $script:gnupgHome -Force | Out-Null
  if (Test-Path Env:GNUPGHOME) {
    $script:oldGnuPgHome = $env:GNUPGHOME
    $script:oldGnuPgHomeSet = $true
  }
  $env:GNUPGHOME = $script:gnupgHome

  $releaseUrl = "${BaseUrl}/download/${tag}"
  $checksumPath = Join-Path $script:tempDir $assets.ChecksumFile
  $signaturePath = Join-Path $script:tempDir $assets.SignatureFile
  $publicKeyPath = Join-Path $script:tempDir $assets.PublicKeyFile
  $archivePath = Join-Path $script:tempDir $assets.ArchiveFile

  Get-ReleaseFile -Uri "${releaseUrl}/$($assets.ChecksumFile)" -OutFile $checksumPath
  Get-ReleaseFile -Uri "${releaseUrl}/$($assets.SignatureFile)" -OutFile $signaturePath
  Get-ReleaseFile -Uri "${releaseUrl}/$($assets.PublicKeyFile)" -OutFile $publicKeyPath
  Test-ChecksumSignature -SignaturePath $signaturePath -ChecksumPath $checksumPath -ChecksumFile $assets.ChecksumFile -PublicKeyPath $publicKeyPath -PublicKeyFile $assets.PublicKeyFile -ExpectedFingerprint $SigningFingerprint

  Get-ReleaseFile -Uri "${releaseUrl}/$($assets.ArchiveFile)" -OutFile $archivePath
  Test-ArchiveChecksum -ChecksumPath $checksumPath -ChecksumFile $assets.ChecksumFile -ArchivePath $archivePath -ArchiveFile $assets.ArchiveFile
  $installedPath = Install-ReleaseBinary -ArchivePath $archivePath -ArchiveFile $assets.ArchiveFile -BinaryName $assets.BinaryName -InstallDir $InstallDir -Os $Os

  $skipPathUpdate = $NoPathUpdate.IsPresent -or ([Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_NO_PATH_UPDATE') -eq '1')
  if ($Os -eq 'windows') {
    Update-WindowsUserPath -InstallDir $InstallDir -SkipPathUpdate $skipPathUpdate
  } else {
    Update-UnixPath -InstallDir $InstallDir -SkipPathUpdate $skipPathUpdate
  }

  Write-Host "Installed jitguard $Version to $installedPath"
  Write-Host 'Next: run "jitguard login" and confirm the code in Slack with /jit enroll <code>.'
}

$script:exitCode = 0
try {
  Invoke-Installer
} catch {
  [Console]::Error.WriteLine("install.ps1: error: $($_.Exception.Message)")
  $script:exitCode = 1
} finally {
  Invoke-Cleanup
}
exit $script:exitCode
