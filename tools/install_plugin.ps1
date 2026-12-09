param(
    [string]$GameDir = 'E:\SteamLibrary\steamapps\common\Granblue Fantasy Relink',
    [string]$Source = ''
)

# Installs the freshly built plugin into the game directory.
# The game must be closed: the loader keeps xinput9_1_0.dll mapped while running.

$root = Split-Path -Parent $PSScriptRoot
if (-not $Source) { $Source = Join-Path $root 'plugin\xinput9_1_0.dll' }
$target = Join-Path $GameDir 'xinput9_1_0.dll'

if (-not (Test-Path $Source)) { throw "source not found: $Source" }
if (-not (Test-Path $GameDir)) { throw "game dir not found: $GameDir" }

$running = Get-Process -Name 'granblue_fantasy_relink' -ErrorAction SilentlyContinue
if ($running) {
    Write-Host "[X] game is running (pid $($running.Id)) - close it first, then rerun" -ForegroundColor Red
    exit 1
}

if (Test-Path $target) {
    $backup = "$target.$(Get-Date -Format 'MMdd-HHmmss').bak"
    Copy-Item -LiteralPath $target -Destination $backup -Force
    Write-Host "backup -> $backup"
}
Copy-Item -LiteralPath $Source -Destination $target -Force
Get-Item $target | Select-Object FullName, Length, LastWriteTime
Write-Host "installed. start the game, then run tools\watch_room.ps1 -Watch"
