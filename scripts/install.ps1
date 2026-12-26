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

$script:exitCode = 0
try {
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
    $BaseUrl = 'https://github.com/JITGuard/jitguard-cli/releases'
  }
  if ([string]::IsNullOrWhiteSpace($SigningFingerprint)) {
    $SigningFingerprint = [Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_SIGNING_FINGERPRINT')
  }
  $BaseUrl = $BaseUrl.TrimEnd('/')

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
    # Older/newer runtimes may not need or allow this.
  }

  $os = Get-OsName
  $arch = Get-ArchName

  if (-not [string]::IsNullOrWhiteSpace($Version)) {
    $tag = $Version.Trim()
  } else {
    $finalUri = (Get-FinalUri -Uri "${BaseUrl}/latest").TrimEnd('/')
    $tag = ($finalUri -split '/')[-1]
  }
  if (-not $tag.StartsWith('v')) {
    $tag = "v$tag"
  }
  $Version = $tag.Substring(1)
  if ($Version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.+-]+)?$') {
    throw "invalid release version '$Version'"
  }
  $tag = "v$Version"

  if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    if ($os -eq 'windows') {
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

  $archiveFile = "jitguard_${Version}_${os}_${arch}.zip"
  $checksumFile = "jitguard_${Version}_SHA256SUMS"
  $signatureFile = "${checksumFile}.sig"
  $publicKeyFile = 'jitguard-cli-signing-key.asc'
  $binaryName = 'jitguard'
  if ($os -eq 'windows') {
    $binaryName = 'jitguard.exe'
  }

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
  $checksumPath = Join-Path $script:tempDir $checksumFile
  $signaturePath = Join-Path $script:tempDir $signatureFile
  $publicKeyPath = Join-Path $script:tempDir $publicKeyFile
  $archivePath = Join-Path $script:tempDir $archiveFile

  Get-ReleaseFile -Uri "${releaseUrl}/${checksumFile}" -OutFile $checksumPath
  Get-ReleaseFile -Uri "${releaseUrl}/${signatureFile}" -OutFile $signaturePath
  Get-ReleaseFile -Uri "${releaseUrl}/${publicKeyFile}" -OutFile $publicKeyPath

  $importErrorFile = Join-Path $script:tempDir 'gpg.import.stderr'
  Invoke-NativeContinue { & gpg --batch --quiet --import $publicKeyPath 1> $null 2> $importErrorFile }
  if ($LASTEXITCODE -ne 0) {
    $importError = ''
    if (Test-Path -LiteralPath $importErrorFile) {
      $importError = Get-Content -LiteralPath $importErrorFile -Raw
    }
    throw "failed to import the release signing key from ${publicKeyFile}: $($importError.Trim())"
  }

  $statusFile = Join-Path $script:tempDir 'gpg.status'
  $errorFile = Join-Path $script:tempDir 'gpg.stderr'
  Invoke-NativeContinue { & gpg --batch --quiet --status-fd 1 --verify $signaturePath $checksumPath 1> $statusFile 2> $errorFile }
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
    throw "GPG signature verification failed for ${checksumFile}"
  }
  $validMatch = [regex]::Match($status, '(?m)^\[GNUPG:\] VALIDSIG (\S+)(.*)$')
  if (-not $validMatch.Success) {
    throw 'GPG did not report a valid signature'
  }
  $validFingerprint = $validMatch.Groups[1].Value.ToUpperInvariant()
  $validTokens = ($validMatch.Groups[0].Value -split '\s+')
  $primaryFingerprint = $validTokens[$validTokens.Length - 1].ToUpperInvariant()
  if (-not [string]::IsNullOrWhiteSpace($SigningFingerprint)) {
    $expected = ($SigningFingerprint -replace '\s', '').ToUpperInvariant()
    if ($expected.StartsWith('0X')) {
      $expected = $expected.Substring(2)
    }
    if ($validFingerprint -ne $expected -and $primaryFingerprint -ne $expected) {
      throw "signing key fingerprint mismatch: expected ${expected}, got ${validFingerprint}"
    }
  }

  Get-ReleaseFile -Uri "${releaseUrl}/${archiveFile}" -OutFile $archivePath

  $actualHash = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
  $checksumMatches = @()
  foreach ($line in (Get-Content -LiteralPath $checksumPath)) {
    $trimmed = $line.Trim()
    if ($trimmed.Length -eq 0) {
      continue
    }
    $fields = $trimmed -split '\s+'
    if ($fields.Count -ne 2) {
      throw "malformed checksum line '$line' in ${checksumFile}"
    }
    $name = $fields[1].TrimStart('*')
    if ($name -eq $archiveFile) {
      $checksumMatches += $fields[0].ToLowerInvariant()
    }
  }
  if ($checksumMatches.Count -ne 1) {
    throw "expected exactly one checksum entry for ${archiveFile} in ${checksumFile}, found $($checksumMatches.Count)"
  }
  $expectedHash = $checksumMatches[0]
  if ($expectedHash -notmatch '^[0-9a-f]{64}$') {
    throw "invalid SHA-256 digest for ${archiveFile} in ${checksumFile}"
  }
  if ($actualHash -ne $expectedHash) {
    throw "checksum mismatch for ${archiveFile}: expected ${expectedHash}, got ${actualHash}"
  }

  $extractDir = Join-Path $script:tempDir 'extract'
  Expand-Archive -LiteralPath $archivePath -DestinationPath $extractDir -Force
  $extractedPath = Join-Path $extractDir $binaryName
  if (-not (Test-Path -LiteralPath $extractedPath -PathType Leaf)) {
    throw "archive ${archiveFile} does not contain ${binaryName}"
  }
  if ((Get-Item -LiteralPath $extractedPath).Length -le 0) {
    throw "extracted ${binaryName} binary is empty"
  }

  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  $installedPath = Join-Path $InstallDir $binaryName
  $stagedPath = Join-Path $InstallDir (".${binaryName}.install.$PID")
  Copy-Item -LiteralPath $extractedPath -Destination $stagedPath -Force
  if ($os -ne 'windows') {
    Invoke-NativeContinue { & chmod 0755 $stagedPath }
    if ($LASTEXITCODE -ne 0) {
      Remove-Item -LiteralPath $stagedPath -Force -ErrorAction SilentlyContinue
      throw "failed to make staged jitguard executable"
    }
  }
  Move-Item -LiteralPath $stagedPath -Destination $installedPath -Force

  $skipPathUpdate = $NoPathUpdate.IsPresent -or ([Environment]::GetEnvironmentVariable('JITGUARD_INSTALL_NO_PATH_UPDATE') -eq '1')
  if ($os -eq 'windows') {
    $processPath = [Environment]::GetEnvironmentVariable('Path', 'Process')
    $processEntries = @()
    if (-not [string]::IsNullOrWhiteSpace($processPath)) {
      $processEntries = @($processPath -split ';' | Where-Object { $_ -ne '' })
    }
    if ($processEntries -notcontains $InstallDir) {
      if ($skipPathUpdate) {
        Write-Host "Note: $InstallDir is not on your PATH. Add it to your PATH to run jitguard."
      } else {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $userEntries = @()
        if (-not [string]::IsNullOrWhiteSpace($userPath)) {
          $userEntries = @($userPath -split ';' | Where-Object { $_ -ne '' })
        }
        if ($userEntries -notcontains $InstallDir) {
          $newUserPath = if ($userEntries.Count -eq 0) { $InstallDir } else { ($userEntries + $InstallDir) -join ';' }
          [Environment]::SetEnvironmentVariable('Path', $newUserPath, 'User')
        }
        $env:PATH = if ($processPath) { "$InstallDir;$processPath" } else { $InstallDir }
        Write-Host "Added $InstallDir to your user PATH. Open a new terminal to use jitguard."
      }
    }
  } else {
    $pathEntries = @()
    if (-not [string]::IsNullOrWhiteSpace($env:PATH)) {
      $pathEntries = @($env:PATH -split ':')
    }
    if ($pathEntries -notcontains $InstallDir) {
      $pathLine = "export PATH=`"$InstallDir`:`$PATH`""
      if ($skipPathUpdate -or [string]::IsNullOrWhiteSpace($env:HOME)) {
        Write-Host "Note: $InstallDir is not on your PATH. Add it with: $pathLine"
      } else {
        $profiles = @(
          (Join-Path $env:HOME '.profile'),
          (Join-Path $env:HOME '.bashrc'),
          (Join-Path $env:HOME '.zshrc'),
          (Join-Path $env:HOME '.zprofile')
        )
        foreach ($profilePath in $profiles) {
          if ((Test-Path -LiteralPath $profilePath) -or ($profilePath -eq $profiles[0])) {
            $existing = @()
            if (Test-Path -LiteralPath $profilePath) {
              $existing = @(Get-Content -LiteralPath $profilePath)
            }
            if ($existing -notcontains $pathLine) {
              $block = @('# Added by jitguard installer', $pathLine)
              Add-Content -LiteralPath $profilePath -Value $block
            }
          }
        }
        Write-Host "Added $InstallDir to your PATH in your shell profile. Open a new shell or run: $pathLine"
      }
    }
  }

  Write-Host "Installed jitguard $Version to $installedPath"
  Write-Host 'Next: run "jitguard login" and confirm the code in Slack with /jit enroll <code>.'
} catch {
  [Console]::Error.WriteLine("install.ps1: error: $($_.Exception.Message)")
  $script:exitCode = 1
} finally {
  Invoke-Cleanup
}
exit $script:exitCode
