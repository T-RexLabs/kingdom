#Requires -RunAsAdministrator
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$package = Get-AppxPackage -Name 'Kingdom.CLI'
if (!$package -or @($package).Count -ne 1) {
    throw 'Install one signed Kingdom.CLI package for the current user before configuring its broker firewall rules.'
}

# Scope the host listener to loopback on both sides. The manifest firewall rule
# schema supports program and port, but it cannot express these address limits.
foreach ($program in 'kd.exe', 'kingdomd.exe') {
    $executable = Join-Path $package.InstallLocation $program
    if (!(Test-Path -LiteralPath $executable -PathType Leaf)) {
        throw "The installed Kingdom package is missing $program."
    }
    # Rules are machine-wide, while MSIX versions can differ across users.
    $rule = "Kingdom.Sandbox.Broker.$($package.PackageFullName).$program"
    $existing = Get-NetFirewallRule -Name $rule -ErrorAction SilentlyContinue
    if ($existing) { Remove-NetFirewallRule -InputObject $existing }
    New-NetFirewallRule -Name $rule -DisplayName "Kingdom Sandbox Broker ($program)" `
        -Group 'Kingdom Sandbox Broker' -Direction Inbound -Action Allow -Program $executable `
        -Profile Any -Protocol TCP -LocalPort '49152-65535' `
        -LocalAddress '127.0.0.1' -RemoteAddress '127.0.0.1' | Out-Null
}
