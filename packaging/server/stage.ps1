# Collects the built Triptych server into server-<version>.zip: the programs
# and their DLLs, the opcode files, the defaults the server reads from its own
# folder, and the two config examples the launcher fills in. Debug symbols go
# into symbols-<version>.zip.
#
# Usage: stage.ps1 -Source <triptych checkout> -Build <cmake build folder> -Out <dist> -Version <version>
param(
    [Parameter(Mandatory)] [string] $Source,
    [Parameter(Mandatory)] [string] $Build,
    [Parameter(Mandatory)] [string] $Out,
    [Parameter(Mandatory)] [string] $Version
)
$ErrorActionPreference = 'Stop'

$srv = Join-Path $Source 'Release-NMS-Server'
$bin = Join-Path $Build 'bin\Release'
$stage = Join-Path ([IO.Path]::GetTempPath()) "multieq-server-$([guid]::NewGuid())"
New-Item -ItemType Directory -Force $stage, $Out | Out-Null

# Programs and the DLLs vcpkg placed next to them.
Get-ChildItem $bin -File | Where-Object { $_.Extension -in '.exe', '.dll' } | Copy-Item -Destination $stage
$required = 'world.exe', 'zone.exe', 'loginserver.exe', 'ucs.exe', 'queryserv.exe', 'eqlaunch.exe',
    'shared_memory.exe', 'export_client_files.exe', 'import_client_files.exe'
foreach ($e in $required) {
    if (-not (Test-Path (Join-Path $stage $e))) { throw "the build did not produce $e" }
}

# Opcode files for every client the server speaks to, and the login server's.
Copy-Item (Join-Path $srv 'utils\patches\*.conf') $stage
Copy-Item (Join-Path $srv 'loginserver\login_util\*.conf') $stage

# Files the server reads from its own folder.
foreach ($f in 'plugin.pl', 'mime.types', 'log.ini') {
    Copy-Item (Join-Path $srv "utils\defaults\$f") $stage
}

# Config examples the launcher fills in (database account, ports, secrets).
Copy-Item (Join-Path $srv 'eqemu_config.json.example') $stage
Copy-Item (Join-Path $srv 'login.json.example') $stage
Copy-Item (Join-Path $srv 'LICENSE') (Join-Path $stage 'LICENSE-EQEmu.txt')

$zip = Join-Path $Out "server-$Version.zip"
Remove-Item $zip -ErrorAction SilentlyContinue
& 7z a -tzip -mx=7 $zip (Join-Path $stage '*') | Out-Null
if ($LASTEXITCODE -ne 0) { throw "7z failed with exit code $LASTEXITCODE" }

$pdbs = @(Get-ChildItem $bin -Filter *.pdb -File)
if ($pdbs.Count -gt 0) {
    $sym = Join-Path $Out "symbols-$Version.zip"
    Remove-Item $sym -ErrorAction SilentlyContinue
    & 7z a -tzip -mx=7 $sym @($pdbs.FullName) | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "7z failed with exit code $LASTEXITCODE" }
}

Get-ChildItem $stage | Sort-Object Name | Format-Table Name, Length -AutoSize | Out-String -Width 200 | Write-Host
Get-ChildItem $Out | Format-Table Name, Length -AutoSize | Out-String | Write-Host
Remove-Item -Recurse -Force $stage
