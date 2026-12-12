<#
.SYNOPSIS
  SELinuxMatrix: boot the pinned Rocky Linux 9 image under KVM in the WSL Ubuntu distro and wait until it is ready.
.DESCRIPTION
  Calls vm-up.sh (install qemu tools, download and verify the image, boot) and vm-wait.sh (getenforce Enforcing,
  docker info over SSH, fixture directory). Writes <RunDir>/vm.json (ssh port, user, host dir, versions) and, in
  <RunDir>/home/.ssh, the private key and known_hosts that the provider picks up through USERPROFILE. Exit code 0 only
  when the VM is ready. The caller (SELinuxMatrix) always runs vm-down.ps1 afterwards.
#>
param(
    [Parameter(Mandatory)][string]$RunDir,
    [Parameter(Mandatory)][string]$ImageName,
    [Parameter(Mandatory)][string]$ImageSha256,
    [int]$Port = 12522,
    [int]$MemoryMB = 2048,
    [int]$Cpus = 2,
    [int]$ReadyTimeoutSec = 1200,
    [string]$HostDir = '/srv/tfacc-selinux',
    # Host key types the VM's sshd offers and known_hosts lists (comma list). 'ed25519' = an ed25519-only server.
    [string]$HostKeyTypes = 'ecdsa,ed25519,rsa'
)
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'wsl.ps1')
$sshDir = Join-Path $RunDir 'home/.ssh'
New-Item -ItemType Directory -Force $sshDir | Out-Null
$keyDir = ConvertTo-WslPath $sshDir

$up = Invoke-SELinuxWslScript (Join-Path $PSScriptRoot 'vm-up.sh') @($SELinuxWslWork, $ImageName, $ImageSha256, "$Port", "$MemoryMB", "$Cpus", $keyDir)
if ($up.ExitCode -ne 0) { Write-Host "vm-up.sh failed (exit $($up.ExitCode))"; exit 1 }

$wait = Invoke-SELinuxWslScript (Join-Path $PSScriptRoot 'vm-wait.sh') @($SELinuxWslWork, "$Port", "$ReadyTimeoutSec", $keyDir, $HostDir, $HostKeyTypes)
$ready = $wait.Output | Where-Object { $_ -match '^READY ' } | Select-Object -Last 1
if ($wait.ExitCode -ne 0 -or -not $ready) { Write-Host "vm-wait.sh failed (exit $($wait.ExitCode))"; exit 1 }
$info = @{}
foreach ($m in [regex]::Matches($ready, '(\w+)=(\S+)')) { $info[$m.Groups[1].Value] = $m.Groups[2].Value }
[pscustomobject]@{
    port = $Port; user = 'rocky'; hostDir = $HostDir; enforce = $info.enforce; docker = $info.docker; rocky = $info.rocky; secopts = $info.secopts
} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $RunDir 'vm.json') -Encoding utf8
exit 0
