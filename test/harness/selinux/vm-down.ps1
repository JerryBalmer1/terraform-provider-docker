<#
.SYNOPSIS
  SELinuxMatrix: stop the VM, delete its overlay disk, seed and key, and check that no qemu process is left.
.DESCRIPTION
  Safe to run when nothing is running. Leaves the cached base image in WSL (/var/lib/tpd-selinux/cache). Exit code 1
  when a qemu process of the VM is still alive.
#>
$ErrorActionPreference = 'Continue'
. (Join-Path $PSScriptRoot 'wsl.ps1')
$r = Invoke-SELinuxWslScript (Join-Path $PSScriptRoot 'vm-down.sh') @($SELinuxWslWork)
exit $(if ($r.ExitCode -eq 0) { 0 } else { 1 })
