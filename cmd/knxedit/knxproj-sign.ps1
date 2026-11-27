<#
.SYNOPSIS
Signs the folders of an ETS project archive (.knxproj) with the signing library of the installed
ETS, so that ETS imports a project that knxedit changed.

.DESCRIPTION
Each folder of the archive (P-xxxx, the project; M-xxxx, the data of a manufacturer) has a
signature next to it (P-xxxx.signature, M-xxxx.signature). The script checks each with
CheckDirectorySignature of Knx.Ets.XmlSigning.dll and signs the folders whose signature does not
check (or all, with -All) with its SignDirectory, as ETS does when it exports a project; the files
are written without the byte order mark that the library puts first, as ETS writes them. The other
entries of the archive are not changed. Windows PowerShell 5.1 (.NET Framework) and ETS 5 or 6.

The calls are those of the knxproj skill of coil-claude-skills (knxproj_lib.load_signer).

.EXAMPLE
powershell -NoProfile -ExecutionPolicy Bypass -File knxproj-sign.ps1 C:\tmp\project.knxproj
Signs in place; the archive before is kept as project.knxproj.unsigned.

.EXAMPLE
powershell -NoProfile -ExecutionPolicy Bypass -File knxproj-sign.ps1 C:\tmp\project.knxproj -Check
Only reports the state of each signature.
#>
param(
    [Parameter(Mandatory = $true, Position = 0)][string]$Path,
    [string]$Out,
    [string]$Dll,
    [switch]$All,
    [switch]$Check
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem

$Path = (Resolve-Path $Path).Path

if (-not $Dll) {
    foreach ($r in 'C:\Program Files (x86)\ETS6', 'C:\Program Files\ETS6', 'C:\Program Files (x86)\ETS5', 'C:\Program Files\ETS5') {
        $p = Join-Path $r 'Knx.Ets.XmlSigning.dll'
        if (Test-Path $p) { $Dll = $p; break }
    }
}

if (-not $Dll) { throw 'Knx.Ets.XmlSigning.dll not found: ETS 5 or 6 must be installed, or give -Dll' }

$asm = [Reflection.Assembly]::LoadFrom($Dll)
$type = $asm.GetType('Knx.Ets.XmlSigning.XmlSigning')
$flags = [Reflection.BindingFlags]'NonPublic, Public, Static'
$sign = $type.GetMethod('SignDirectory', $flags)
$checkDir = $type.GetMethod('CheckDirectorySignature', $flags)

if (-not $sign -or -not $checkDir) { throw "$Dll has no SignDirectory/CheckDirectorySignature: another version of ETS?" }

$valid = 'SignatureFoundAndValid'
$bom = [byte[]](0xEF, 0xBB, 0xBF)

$tmp = Join-Path $env:TEMP ('knxproj-sign-' + [guid]::NewGuid())
[IO.Compression.ZipFile]::ExtractToDirectory($Path, $tmp)

try {
    $signed = @{}

    foreach ($dir in Get-ChildItem -Path $tmp -Directory | Sort-Object Name) {
        $state = $checkDir.Invoke($null, [object[]]@($dir.FullName, $null)).ToString()

        if ($Check -or (-not $All -and $state -eq $valid)) {
            '{0}: {1}' -f $dir.Name, $state
            continue
        }

        $sign.Invoke($null, [object[]]@($dir.FullName, $false, $null)) | Out-Null

        $file = Join-Path $tmp ($dir.Name + '.signature')
        $sig = [IO.File]::ReadAllBytes($file)

        if ($sig.Length -ge 3 -and $sig[0] -eq $bom[0] -and $sig[1] -eq $bom[1] -and $sig[2] -eq $bom[2]) {
            $sig = $sig[3..($sig.Length - 1)]
            [IO.File]::WriteAllBytes($file, $sig)
        }

        $now = $checkDir.Invoke($null, [object[]]@($dir.FullName, $null)).ToString()
        if ($now -ne $valid) { throw "$($dir.Name): signed, but the signature checks $now" }

        $signed[$dir.Name] = $sig
        '{0}: {1} -> signed' -f $dir.Name, $state
    }

    if ($Check -or $signed.Count -eq 0) { return }

    if (-not $Out) {
        Copy-Item -Path $Path -Destination ($Path + '.unsigned') -Force
        $Out = $Path
    } elseif ($Out -ne $Path) {
        Copy-Item -Path $Path -Destination $Out -Force
    }

    $zip = [IO.Compression.ZipFile]::Open($Out, [IO.Compression.ZipArchiveMode]::Update)

    try {
        foreach ($name in $signed.Keys) {
            $entry = $zip.GetEntry($name + '.signature')
            if ($entry) { $entry.Delete() }

            $entry = $zip.CreateEntry($name + '.signature', [IO.Compression.CompressionLevel]::Optimal)
            $w = $entry.Open()
            $w.Write($signed[$name], 0, $signed[$name].Length)
            $w.Close()
        }
    } finally {
        $zip.Dispose()
    }

    'Wrote ' + $Out
} finally {
    Remove-Item -Recurse -Force $tmp
}
