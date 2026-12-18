# Builds client-<version>.zip: the overlay copied into the game folder, which is
# Release-NMS-Client\ClientFiles (UI windows for each skin, GlobalLoad files)
# plus the freshly built dinput8.dll at the root.
#
# Usage: stage.ps1 -Source <triptych checkout> -Out <dist> -Version <version>
param(
    [Parameter(Mandatory)] [string] $Source,
    [Parameter(Mandatory)] [string] $Out,
    [Parameter(Mandatory)] [string] $Version
)
$ErrorActionPreference = 'Stop'

$client = Join-Path $Source 'Release-NMS-Client'
$dll = Get-ChildItem $client -Recurse -Filter dinput8.dll -File |
    Where-Object { $_.FullName -notmatch '\\ClientFiles\\' } |
    Sort-Object LastWriteTime -Descending | Select-Object -First 1
if (-not $dll) { throw 'dinput8.dll was not built' }
Write-Host "Using $($dll.FullName) ($($dll.Length) bytes)"

# A 32-bit DLL is required: RoF2's eqgame.exe is a 32-bit program.
$bytes = [IO.File]::ReadAllBytes($dll.FullName)
$pe = [BitConverter]::ToInt32($bytes, 0x3c)
$machine = [BitConverter]::ToUInt16($bytes, $pe + 4)
if ($machine -ne 0x14c) { throw ('dinput8.dll is not a 32-bit DLL (machine 0x{0:x})' -f $machine) }

$stage = Join-Path ([IO.Path]::GetTempPath()) "multieq-client-$([guid]::NewGuid())"
New-Item -ItemType Directory -Force $stage, $Out | Out-Null
Copy-Item -Recurse (Join-Path $client 'ClientFiles\*') $stage
Copy-Item $dll.FullName (Join-Path $stage 'dinput8.dll')

$zip = Join-Path $Out "client-$Version.zip"
Remove-Item $zip -ErrorAction SilentlyContinue
& 7z a -tzip -mx=7 $zip (Join-Path $stage '*') | Out-Null
if ($LASTEXITCODE -ne 0) { throw "7z failed with exit code $LASTEXITCODE" }
Get-ChildItem $Out | Format-Table Name, Length -AutoSize | Out-String | Write-Host
Remove-Item -Recurse -Force $stage
