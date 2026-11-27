$ErrorActionPreference = "Stop"
$InstallDir = Join-Path $env:LOCALAPPDATA "devcockpit\bin"
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null

$BaseUrl = if ($env:DEVCOCKPIT_DOWNLOAD_BASE) { $env:DEVCOCKPIT_DOWNLOAD_BASE } else { "https://github.com/devcockpit/devcockpit/releases/latest/download" }

Write-Host "Installing devcockpit for Windows (amd64) into $InstallDir..."
Invoke-WebRequest -Uri "$BaseUrl/devcockpit-windows-amd64.exe" -OutFile (Join-Path $InstallDir "devcockpit.exe")
Invoke-WebRequest -Uri "$BaseUrl/devcockpit-helper-win-amd64.exe" -OutFile (Join-Path $InstallDir "devcockpit-helper-win.exe")

$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($UserPath -notlike "*$InstallDir*") {
    [Environment]::SetEnvironmentVariable("Path", "$UserPath;$InstallDir", "User")
}

Write-Host "Done! Open a new PowerShell window and run 'devcockpit init'."
