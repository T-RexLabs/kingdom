#Requires -RunAsAdministrator
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$packageName = 'Kingdom.CLI'
$ruleGroup = 'Kingdom Sandbox Broker'
$policyStore = 'PersistentStore'
$package = Get-AppxPackage -Name $packageName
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
    $settings = @{
        Enabled = 'True'
        Direction = 'Inbound'
        Action = 'Allow'
        Program = $executable
        Profile = 'Any'
        Protocol = 'TCP'
        LocalPort = '49152-65535'
        LocalAddress = '127.0.0.1'
        RemoteAddress = '127.0.0.1'
    }
    $existing = Get-NetFirewallRule -Name $rule -PolicyStore $policyStore -ErrorAction SilentlyContinue
    if ($existing) {
        if ($existing.Group -ne $ruleGroup) { throw "Firewall rule `"$rule`" is already in use." }
        Set-NetFirewallRule -InputObject $existing @settings | Out-Null
    } else {
        New-NetFirewallRule -Name $rule -DisplayName "Kingdom Sandbox Broker ($program)" `
            -Group $ruleGroup -PolicyStore $policyStore @settings | Out-Null
    }
}

# Prune only versioned rules owned by Kingdom. Query every user before
# removing anything so users with another installed version keep their rule.
$managedRules = @(Get-NetFirewallRule -Group $ruleGroup -PolicyStore $policyStore)
$installedNames = @{}
foreach ($installed in (Get-AppxPackage -Name $packageName -AllUsers)) {
    $installedNames[$installed.PackageFullName] = $true
}
if (!$installedNames.ContainsKey($package.PackageFullName)) {
    throw 'The installed Kingdom package changed while configuring firewall rules. Run this script again.'
}
foreach ($rule in $managedRules) {
    if ($rule.Name -match '^Kingdom\.Sandbox\.Broker\.(Kingdom\.CLI_\d+\.\d+\.\d+\.\d+_[a-z0-9]+_[a-z0-9.-]*_[a-z0-9]{13})\.(?:kd|kingdomd)\.exe$' -and
        !$installedNames.ContainsKey($Matches[1])) {
        Remove-NetFirewallRule -InputObject $rule
    }
}
