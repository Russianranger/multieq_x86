# Builds addon-source-<version>.zip: the client add-on's source
# (Release-NMS-Client without the interface files and spell icons, which reach
# the game folder through client-<version>.zip). The launcher uses it to build
# dinput8.dll on the player's PC with their own switches. Run it before the
# build so that no build output is included.
#
# Usage: source.ps1 -Source <triptych checkout> -Out <dist> -Version <version>
param(
    [Parameter(Mandatory)] [string] $Source,
    [Parameter(Mandatory)] [string] $Out,
    [Parameter(Mandatory)] [string] $Version
)
$ErrorActionPreference = 'Stop'

$client = Join-Path $Source 'Release-NMS-Client'
foreach ($f in 'eqgame_dll\eqgame_dll.vcxproj', 'eqgame_dll\_options.h') {
    if (-not (Test-Path (Join-Path $client $f))) { throw "Release-NMS-Client\$f is missing" }
}

$stage = Join-Path ([IO.Path]::GetTempPath()) "multieq-addon-source-$([guid]::NewGuid())"
New-Item -ItemType Directory -Force $stage, $Out | Out-Null
Get-ChildItem $client -Force |
    Where-Object { $_.Name -notin @('ClientFiles', 'SpellIcons', '.git', '.vs', 'Release', 'Debug') } |
    Copy-Item -Destination $stage -Recurse

$zip = Join-Path $Out "addon-source-$Version.zip"
Remove-Item $zip -ErrorAction SilentlyContinue
& 7z a -tzip -mx=9 $zip (Join-Path $stage '*') | Out-Null
if ($LASTEXITCODE -ne 0) { throw "7z failed with exit code $LASTEXITCODE" }
Get-Item $zip | Format-Table Name, Length -AutoSize | Out-String | Write-Host
Remove-Item -Recurse -Force $stage
