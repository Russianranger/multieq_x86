# Collects the built Triptych server into server-<version>.zip: the programs
# and their DLLs, the opcode files, the defaults the server reads from its own
# folder, the gameplay rule catalog, and the two config examples the launcher
# fills in. Debug symbols go into symbols-<version>.zip.
#
# Every DLL the programs import must be next to them or part of Windows: DLLs
# from the vcpkg dependencies and the Visual C++ runtime (which a home PC may
# not have) are copied in, and anything still missing stops the build.
#
# Usage: stage.ps1 -Source <triptych checkout> -Build <cmake build folder> -Out <dist> -Version <version> -PackTool <packtool.exe>
param(
    [Parameter(Mandatory)] [string] $Source,
    [Parameter(Mandatory)] [string] $Build,
    [Parameter(Mandatory)] [string] $Out,
    [Parameter(Mandatory)] [string] $Version,
    [Parameter(Mandatory)] [string] $PackTool,
    # Perl's bin folder: the launcher puts it on PATH, so perl524.dll is not copied.
    [string] $PerlBin = ''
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

# DLLs: libraries the build made outside bin\Release (zlib-ng1.dll is built
# from source into its own folder), vcpkg's runtime DLLs and the Visual C++
# runtime, as far as imported.
$copyFrom = @()
$copyFrom += Get-ChildItem $Build -Recurse -Filter *.dll -File |
    Where-Object { $_.DirectoryName -ne (Resolve-Path $bin).Path } |
    ForEach-Object DirectoryName | Sort-Object -Unique
$copyFrom += Get-ChildItem (Join-Path $srv 'vcpkg') -Directory -Recurse -ErrorAction SilentlyContinue |
    Where-Object { $_.FullName -match '\\installed\\x64-windows\\bin$' } | ForEach-Object FullName
$vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
$vs = & $vswhere -latest -products * -property installationPath
$redist = Get-ChildItem (Join-Path $vs 'VC\Redist\MSVC') -Directory | Where-Object Name -match '^\d' |
    Sort-Object { [version]$_.Name } -Descending | Select-Object -First 1
if ($redist) {
    $copyFrom += Get-ChildItem (Join-Path $redist.FullName 'x64') -Directory -Filter 'Microsoft.VC14*.CRT' | ForEach-Object FullName
}
Write-Host "Copying missing DLLs from:`n  $($copyFrom -join "`n  ")"
$depArgs = @('deps', '-dir', $stage, '-system', (Join-Path $env:WINDIR 'System32'))
foreach ($d in $copyFrom) { $depArgs += @('-copy-from', $d) }
if ($PerlBin) { $depArgs += @('-runtime-dir', $PerlBin) }
& $PackTool @depArgs
if ($LASTEXITCODE -ne 0) { throw 'the server programs need DLLs that are not in the pack' }

# Opcode files for every client the server speaks to, and the login server's.
Copy-Item (Join-Path $srv 'utils\patches\*.conf') $stage
Copy-Item (Join-Path $srv 'loginserver\login_util\*.conf') $stage

# Files the server reads from its own folder.
foreach ($f in 'plugin.pl', 'mime.types', 'log.ini') {
    Copy-Item (Join-Path $srv "utils\defaults\$f") $stage
}

# Every gameplay rule with its type, default and description, for the
# launcher's rules editor.
& $PackTool rules -header (Join-Path $srv 'common\ruletypes.h') -out (Join-Path $stage 'rule-catalog.json') -source "Triptych server $Version"
if ($LASTEXITCODE -ne 0) { throw 'reading the gameplay rules from ruletypes.h failed' }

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
