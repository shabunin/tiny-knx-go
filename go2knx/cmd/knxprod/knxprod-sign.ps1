<#
.SYNOPSIS
Signs a product database folder written by knxprod with the signing library of the installed ETS
and packs it into a .knxprod that ETS imports.

.DESCRIPTION
The folder holds knx_master.xml and M-xxxx/ with Catalog.xml, Hardware.xml and one file per
application program, whose IDs end in the placeholder fingerprint -0000. As the converter of ETS
(and OpenKNXproducer) does, with Knx.Ets.XmlSigning.dll:

 1. ApplicationProgramHasher hashes each application program and patches its IDs with the
    fingerprint of the hash, which renames it (M-00FA_A-7406-10-0000 -> M-00FA_A-7406-10-XXXX);
 2. HardwareSigner puts the hashes and the new IDs into Hardware.xml (registration key knxconv);
 3. CatalogIdPatcher patches the Hardware2Program IDs in Catalog.xml;
 4. SignDirectory writes M-xxxx.signature.

The folder is copied first and stays as it is. Windows PowerShell 5.1 (.NET Framework) and ETS 6.

.EXAMPLE
powershell -NoProfile -ExecutionPolicy Bypass -File knxprod-sign.ps1 C:\tmp\tkbio4 C:\tmp\TKBIO4.knxprod
#>
param(
    [Parameter(Mandatory = $true, Position = 0)][string]$Folder,
    [Parameter(Mandatory = $true, Position = 1)][string]$Out,
    [string]$Ets,
    [string]$Schema = 'Version20'
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem

$Folder = (Resolve-Path $Folder).Path
$Out = [IO.Path]::GetFullPath($Out)

if (-not $Ets) {
    foreach ($r in 'C:\Program Files (x86)\ETS6', 'C:\Program Files\ETS6') {
        if (Test-Path (Join-Path $r 'Knx.Ets.XmlSigning.dll')) { $Ets = $r; break }
    }
}

if (-not $Ets) { throw 'Knx.Ets.XmlSigning.dll not found: ETS 6 must be installed, or give -Ets' }

$signing = [Reflection.Assembly]::LoadFrom((Join-Path $Ets 'Knx.Ets.XmlSigning.dll'))
$common = [Reflection.Assembly]::LoadFrom((Join-Path $Ets 'Knx.Ets.Common.dll'))
$model = [Reflection.Assembly]::LoadFrom((Join-Path $Ets 'Knx.Ets.Xml.ObjectModel.dll'))

$schemaVersion = [Enum]::Parse($common.GetType('Knx.Ets.Common.Schema.KnxXmlSchemaVersion'), $Schema)
$knxconv = [Enum]::Parse($model.GetType('Knx.Ets.Xml.ObjectModel.RegistrationKey'), 'knxconv')

function New-Signer([string]$name, [object[]]$arguments) {
    $type = $signing.GetType('Knx.Ets.XmlSigning.Signer.' + $name)
    $ctor = $type.GetConstructors() | Where-Object { $_.GetParameters().Count -eq $arguments.Count } | Select-Object -First 1
    if (-not $ctor) { throw "$name has no constructor of $($arguments.Count) parameters: another version of ETS?" }

    # PowerShell wraps what the pipeline passes in a PSObject, which reflection does not unwrap.
    $plain = [object[]]@($arguments | ForEach-Object { if ($null -eq $_) { $null } else { $_.PSObject.BaseObject } })

    return $ctor.Invoke($plain)
}

function New-Map { return New-Object 'System.Collections.Generic.Dictionary[string,string]' }

$tmp = Join-Path $env:TEMP ('knxprod-sign-' + [guid]::NewGuid())
Copy-Item -Recurse -Path $Folder -Destination $tmp

try {
    $master = Join-Path $tmp 'knx_master.xml'
    if (-not (Test-Path $master)) { throw "$Folder has no knx_master.xml (knxprod -master)" }

    foreach ($m in Get-ChildItem -Path $tmp -Directory -Filter 'M-*') {
        $ids = New-Map
        $hashes = New-Map

        foreach ($file in Get-ChildItem -Path $m.FullName -Filter '*_A-*.xml') {
            $hasher = New-Signer 'ApplicationProgramHasher' @($file, (New-Map), $true, $schemaVersion)
            $hasher.HashFile()

            $ids[$hasher.OldApplProgId] = $hasher.NewApplProgId
            $hashes[$hasher.NewApplProgId] = $hasher.GeneratedHashString

            $new = $hasher.NewNameWithNewFingerprint
            if ($new -and (Test-Path $file.FullName) -and $new.FullName -ne $file.FullName) {
                Move-Item -Force -Path $file.FullName -Destination $new.FullName
            }

            '{0} -> {1}' -f $hasher.OldApplProgId, $hasher.NewApplProgId
        }

        $hardware = New-Object IO.FileInfo (Join-Path $m.FullName 'Hardware.xml')
        $signer = New-Signer 'HardwareSigner' @($hardware, $ids, $hashes, $true, $knxconv, $schemaVersion)
        $signer.SignFile()

        $h2p = New-Map
        foreach ($k in $signer.OldNewIdMappings.Keys) { $h2p[$k] = $signer.OldNewIdMappings[$k] }

        $catalog = New-Object IO.FileInfo (Join-Path $m.FullName 'Catalog.xml')
        $patcher = New-Signer 'CatalogIdPatcher' @($catalog, $h2p, $schemaVersion)
        $patcher.Patch()

        $sign = $signing.GetType('Knx.Ets.XmlSigning.XmlSigning').GetMethod('SignDirectory', [Reflection.BindingFlags]'NonPublic, Public, Static')
        $sign.Invoke($null, [object[]]@($m.FullName, $false, $null)) | Out-Null

        '{0}: signed' -f $m.Name
    }

    if (Test-Path $Out) { Remove-Item -Force $Out }
    # ZipFile.CreateFromDirectory of .NET Framework separates folders with backslashes. The
    # product databases of manufacturers have an entry for the folder too.
    $zip = [IO.Compression.ZipFile]::Open($Out, [IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($d in Get-ChildItem -Directory -Path $tmp | Sort-Object Name) { $zip.CreateEntry($d.Name + '/') | Out-Null }

        foreach ($f in Get-ChildItem -Recurse -File -Path $tmp | Sort-Object FullName) {
            $name = $f.FullName.Substring($tmp.Length + 1).Replace('\', '/')
            [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $f.FullName, $name) | Out-Null
        }
    } finally {
        $zip.Dispose()
    }

    'Wrote ' + $Out
} finally {
    Remove-Item -Recurse -Force $tmp
}
