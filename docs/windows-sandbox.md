# Windows Shell Sandbox

Kingdom uses the Windows ProcessContainer API and a Job Object for every managed shell command. The Windows host needs a serviced Windows 11 build with Process Security Environment (PSEC) 1.1, filesystem deny rules, and ingress controls. Kingdom probes these capabilities and checks actual filesystem access before dispatching shell-capable work. Workspaces and private scratch directories must be on fixed local drives.

## Install the HTTPS Broker Prerequisites

Shell roles with approved HTTPS destinations need the signed Kingdom package and its loopback firewall rules. The Windows SDK tools `MakeAppx.exe` and `SignTool.exe` must be on `PATH`. Use a trusted code-signing certificate with a private key in the current user's Personal certificate store.

Build `kd.exe` and `kingdomd.exe` with the browser UI assets already built, then package them from the repository root. Use `-Architecture arm64` with ARM64 binaries.

```powershell
go build -o bin\kd.exe ./cmd/kd
go build -o bin\kingdomd.exe ./cmd/kingdomd
.\scripts\windows\PackageSandbox.ps1 -KdBinary bin\kd.exe -KingdomdBinary bin\kingdomd.exe -CertificateThumbprint <thumbprint>
Add-AppxPackage -Path .\kingdom-cli.msix
```

In an administrator PowerShell session for the same Windows account, run `.\scripts\windows\InstallSandboxFirewall.ps1`. Run it again after installing a new package version to authorize its executable paths. Each installed version has its own rules for the two executables and IPv4 loopback connections on TCP ports 49152–65535. The script removes rules for versions that are no longer installed by any user.

Launch Kingdom through the package's `kd.exe` or `kingdomd.exe` execution alias. Use `Get-Command kd.exe` to check that the alias in `%LOCALAPPDATA%\Microsoft\WindowsApps` takes precedence over a previously installed binary. Kingdom tests packaged broker access before dispatching shell-capable work with approved HTTPS destinations. Before releasing each shell, the guardian verifies that its sandbox can reach the exact broker endpoint and that another host loopback port remains blocked. Missing package identity or a blocked broker prevents the shell from running. Commands whose role and node class have an empty allowlist use the offline policy.

## Serving Commands: Under Construction

Commands that serve the host, such as a run's dev server, are built from Microsoft's documentation and have not been tested on a Windows host. Nothing about them is guaranteed yet:

- A read-only workspace grants writes to its existing named folders, such as `node_modules`, through nested read-write paths. Whether ProcessContainer applies the narrower grant has not been checked.
- The container admits connections from this host to every port the command listens on, not only its own, because ProcessContainer's ingress policy has no port rules. Connections from the network stay refused.
- Kingdom chooses the port before the command listens, and another program could take it in between.

## pnpm Workspaces

Windows shell setup blocks when a workspace file has multiple hard links. pnpm can create these links when it imports dependencies from its shared store.

Set `packageImportMethod: copy` in `pnpm-workspace.yaml`. Move the generated `node_modules` directories outside the project or use a clean checkout, then run `pnpm install` from the workspace. On pnpm 12.3.4, reinstalling over the existing dependency tree can leave hard links in place even with `--force`. [pnpm settings](https://pnpm.io/settings)

Dependency build scripts can create their own links. If setup still reports a multiply linked file, run `fsutil hardlink list "<path from the error>"` to see which paths share it. Rebuild the dependency with private copies before retrying. [Windows hard-link inspection](https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/fsutil-hardlink)

## Verify on Windows

Run the native ProcessContainer filesystem and lifecycle probe on the intended Windows release.

```powershell
$env:KINGDOM_TEST_WINDOWS_SANDBOX = '1'
go test ./internal/processguardian -run WindowsSandbox -count=1
```

For package verification, start Kingdom from the installed alias in a disposable project. Run a builder command that writes to its workspace and downloads from an approved registry through `HTTPS_PROXY`. Verify that an unapproved host, a direct connection, and another host loopback listener are blocked. Cancel a command with a child process and confirm the workspace is released only after the guardian reports the Job Object empty.
