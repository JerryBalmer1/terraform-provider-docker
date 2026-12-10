#Requires -Version 7.0
<#
.SYNOPSIS
  Shared helper: make sure the host Docker daemon answers, starting Docker Desktop when that is the only thing missing.

.DESCRIPTION
  Dot-sourced by Invoke-E2E.ps1 and harness-up.ps1 (harness-up.sh keeps failing fast; it never starts anything).

  Ensure-HarnessDocker runs `docker info`. When it fails it decides (Get-DockerStartDecision):
    start          Windows, local daemon, Docker Desktop installed, auto-start not turned off
    disabled       HARNESS_DOCKER_AUTOSTART is 0 / false / off / no
    remote         DOCKER_HOST is tcp:// or ssh://: that daemon is not ours to start
    not-windows    only Windows starts Docker Desktop
    not-installed  Docker Desktop.exe not found
  Only `start` launches Docker Desktop (one line printed), then it polls `docker info` every 3 seconds until it
  succeeds or HARNESS_DOCKER_START_TIMEOUT_SEC (default 180) passes. Every other decision, and a timeout, returns the
  failure for the caller to report; the caller keeps its own message and adds the reason / wait time from .Detail.

  The docker, process and sleep calls are separate functions (Invoke-HarnessDockerInfo, Start-HarnessDockerDesktop,
  Start-HarnessSleep) so the Pester tests mock them.
#>

function Get-DockerDesktopPath {
    $root = $env:ProgramFiles
    if (-not $root) { return $null }
    $p = Join-Path $root 'Docker\Docker\Docker Desktop.exe'
    if (Test-Path -LiteralPath $p) { $p } else { $null }
}

function Get-DockerStartDecision {
    param(
        [bool]$IsWindowsHost = $IsWindows,
        [string]$DockerHost = $env:DOCKER_HOST,
        [string]$AutoStart = $env:HARNESS_DOCKER_AUTOSTART,
        [string]$DesktopPath = (Get-DockerDesktopPath)
    )
    if ($AutoStart -and $AutoStart.Trim() -match '^(0|false|off|no)$') { return 'disabled' }
    if (-not $IsWindowsHost) { return 'not-windows' }
    if ($DockerHost -and $DockerHost -match '^(tcp|ssh)://') { return 'remote' }
    if (-not $DesktopPath) { return 'not-installed' }
    'start'
}

function Invoke-HarnessDockerInfo {
    $out = & docker info --format '{{.ServerVersion}}' 2>&1
    [pscustomobject]@{ ExitCode = $LASTEXITCODE; Output = ($out | Out-String).Trim() }
}

function Start-HarnessDockerDesktop([string]$Path) { Start-Process -FilePath $Path | Out-Null }

function Start-HarnessSleep([int]$Seconds) { Start-Sleep -Seconds $Seconds }

# Returns [pscustomobject] Ok, ExitCode, Output (last docker info output), Decision, Started, WaitedSec, Detail.
function Ensure-HarnessDocker {
    $r = Invoke-HarnessDockerInfo
    $res = [pscustomobject]@{ Ok = ($r.ExitCode -eq 0); ExitCode = $r.ExitCode; Output = $r.Output; Decision = ''; Started = $false; WaitedSec = 0; Detail = '' }
    if ($res.Ok) { return $res }

    $path = Get-DockerDesktopPath
    $res.Decision = Get-DockerStartDecision -DesktopPath $path
    if ($res.Decision -ne 'start') {
        $res.Detail = "Docker Desktop was not started ($($res.Decision))."
        return $res
    }

    $timeout = 180
    $t = 0
    if ($env:HARNESS_DOCKER_START_TIMEOUT_SEC -and [int]::TryParse($env:HARNESS_DOCKER_START_TIMEOUT_SEC, [ref]$t) -and $t -gt 0) { $timeout = $t }
    Write-Host "harness: the Docker daemon is not reachable; starting Docker Desktop and waiting up to $timeout s (HARNESS_DOCKER_AUTOSTART=0 turns this off)."
    Start-HarnessDockerDesktop $path
    $res.Started = $true
    $interval = 3
    while ($res.WaitedSec -lt $timeout) {
        Start-HarnessSleep $interval
        $res.WaitedSec += $interval
        $r = Invoke-HarnessDockerInfo
        $res.ExitCode = $r.ExitCode; $res.Output = $r.Output
        if ($r.ExitCode -eq 0) { $res.Ok = $true; return $res }
    }
    $res.Detail = "Docker Desktop was started and waited for $($res.WaitedSec) s (limit $timeout s) without the daemon answering."
    $res
}
