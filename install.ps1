# Boa universal installer for Windows
# Usage:
#   irm https://raw.githubusercontent.com/ZyadWKhedr/Boa/main/install.ps1 | iex
#   $env:BOA_VERSION = "v0.3.3"; irm https://raw.githubusercontent.com/ZyadWKhedr/Boa/main/install.ps1 | iex

param(
    [string]$Version = $env:BOA_VERSION
)

$ErrorActionPreference = "Stop"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$Repo = "ZyadWKhedr/Boa"
$InstallDir = if ($env:BOA_INSTALL_DIR) {
    $env:BOA_INSTALL_DIR
} else {
    Join-Path $env:LOCALAPPDATA "Boa\bin"
}

# Detect architecture
$Arch = $null
try {
    $OSArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLower()
    switch ($OSArch) {
        "x64"   { $Arch = "amd64" }
        "arm64" { $Arch = "arm64" }
    }
} catch {
    # Fallback for older .NET / PowerShell versions
}

if (-not $Arch) {
    switch ($env:PROCESSOR_ARCHITECTURE.ToUpper()) {
        "AMD64" { $Arch = "amd64" }
        "ARM64" { $Arch = "arm64" }
        default {
            Write-Error "Unsupported architecture: $($env:PROCESSOR_ARCHITECTURE)"
            exit 1
        }
    }
}

$AssetName = "boa-windows-$Arch.exe"

if ($Version) {
    if (-not $Version.StartsWith("v")) {
        $Version = "v$Version"
    }
    $BaseUrl = "https://github.com/$Repo/releases/download/$Version"
    Write-Host "Installing Boa $Version for windows-$Arch into $InstallDir..." -ForegroundColor Cyan
} else {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
    Write-Host "Installing latest Boa for windows-$Arch into $InstallDir..." -ForegroundColor Cyan
}

$DownloadUrl = "$BaseUrl/$AssetName"
$ChecksumsUrl = "$BaseUrl/checksums.txt"

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null

$TempDir = Join-Path ([System.IO.Path]::GetTempPath()) ("boa-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $TempDir | Out-Null

try {
    $TempExe = Join-Path $TempDir $AssetName
    $TempSums = Join-Path $TempDir "checksums.txt"

    Invoke-WebRequest -Uri $DownloadUrl -OutFile $TempExe -UseBasicParsing

    # Verify SHA256 checksum if checksums.txt is available
    try {
        Invoke-WebRequest -Uri $ChecksumsUrl -OutFile $TempSums -UseBasicParsing
        $ExpectedLine = Get-Content $TempSums | Where-Object { $_ -match "\s+$([regex]::Escape($AssetName))$" } | Select-Object -First 1
        if ($ExpectedLine) {
            $ExpectedHash = ($ExpectedLine -split "\s+")[0].ToLower()
            $ActualHash = (Get-FileHash -Path $TempExe -Algorithm SHA256).Hash.ToLower()
            if ($ExpectedHash -ne $ActualHash) {
                throw "Checksum verification failed for $AssetName! Expected $ExpectedHash, got $ActualHash."
            }
            Write-Host "Checksum verified." -ForegroundColor Green
        }
    } catch {
        if ($_.Exception.Message -like "Checksum verification failed*") {
            throw
        }
        # Skip checksum check if checksums.txt is not published for this release
    }

    $TargetBoa = Join-Path $InstallDir "boa.exe"
    Move-Item -Path $TempExe -Destination $TargetBoa -Force

    # Create bo.exe alias (hardlink if supported, fallback to copy)
    $AliasPath = Join-Path $InstallDir "bo.exe"
    if (Test-Path $AliasPath) {
        Remove-Item -Path $AliasPath -Force
    }
    try {
        New-Item -ItemType HardLink -Path $AliasPath -Target $TargetBoa | Out-Null
    } catch {
        Copy-Item -Path $TargetBoa -Destination $AliasPath -Force
    }
} finally {
    if (Test-Path $TempDir) {
        Remove-Item -Path $TempDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}

# Add to User PATH if not already present
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
$PathEntries = if ($UserPath) { $UserPath -split ";" | Where-Object { $_ -ne "" } } else { @() }
if ($PathEntries -notcontains $InstallDir) {
    $NewUserPath = (@($PathEntries) + $InstallDir) -join ";"
    [Environment]::SetEnvironmentVariable("Path", $NewUserPath, "User")
    Write-Host "Added $InstallDir to your User PATH." -ForegroundColor Green
}

# Update current session PATH so `bo` works immediately
$SessionEntries = $env:Path -split ";" | Where-Object { $_ -ne "" }
if ($SessionEntries -notcontains $InstallDir) {
    $env:Path = "$InstallDir;$env:Path"
}

Write-Host ""
Write-Host "Successfully installed Boa (boa, bo) into $InstallDir!" -ForegroundColor Green
Write-Host ""
Write-Host "To get started, run:"
Write-Host "  bo"
