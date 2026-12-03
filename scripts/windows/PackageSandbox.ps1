[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$KdBinary,
    [Parameter(Mandatory)][string]$KingdomdBinary,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{40}$')][string]$CertificateThumbprint,
    [ValidateSet('x64', 'arm64')][string]$Architecture = 'x64',
    [ValidatePattern('^\d+\.\d+\.\d+\.\d+$')][string]$Version = '1.0.0.0',
    [string]$OutputPath = 'kingdom-cli.msix'
)

$ErrorActionPreference = 'Stop'
$makeAppx = (Get-Command MakeAppx.exe).Source
$signTool = (Get-Command SignTool.exe).Source
$certificate = Get-Item "Cert:\CurrentUser\My\$CertificateThumbprint"
if (!$certificate.HasPrivateKey) {
    throw 'The signing certificate must have its private key in the current user certificate store.'
}

$output = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
$stage = [IO.Path]::Combine([IO.Path]::GetTempPath(), 'kingdom-msix-' + [guid]::NewGuid())
try {
    $assets = New-Item -Path (Join-Path $stage 'Assets') -ItemType Directory -Force
    Copy-Item -LiteralPath $KdBinary -Destination (Join-Path $stage 'kd.exe')
    Copy-Item -LiteralPath $KingdomdBinary -Destination (Join-Path $stage 'kingdomd.exe')
    [xml]$manifest = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot 'AppxManifest.xml')
    $manifest.Package.Identity.Publisher = $certificate.Subject
    $manifest.Package.Identity.Version = $Version
    $manifest.Package.Identity.ProcessorArchitecture = $Architecture
    $manifest.Save((Join-Path $stage 'AppxManifest.xml'))

    Add-Type -AssemblyName System.Drawing
    foreach ($size in 44, 50, 150) {
        $bitmap = [Drawing.Bitmap]::new($size, $size)
        $image = [Drawing.Graphics]::FromImage($bitmap)
        $font = [Drawing.Font]::new('Segoe UI', [single]($size / 2), [Drawing.FontStyle]::Bold, [Drawing.GraphicsUnit]::Pixel)
        try {
            $image.Clear([Drawing.Color]::FromArgb(24, 39, 29))
            $image.DrawString('K', $font, [Drawing.Brushes]::White, [single]($size / 4), [single]($size / 6))
            $bitmap.Save((Join-Path $assets.FullName "Logo$size.png"), [Drawing.Imaging.ImageFormat]::Png)
        } finally {
            $font.Dispose()
            $image.Dispose()
            $bitmap.Dispose()
        }
    }

    & $makeAppx pack /d $stage /p $output /no
    if ($LASTEXITCODE -ne 0) { throw 'MakeAppx could not create the Kingdom package.' }
    & $signTool sign /fd SHA256 /sha1 $CertificateThumbprint $output
    if ($LASTEXITCODE -ne 0) { throw 'SignTool could not sign the Kingdom package.' }
    Write-Output $output
} finally {
    if (Test-Path -LiteralPath $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
}
