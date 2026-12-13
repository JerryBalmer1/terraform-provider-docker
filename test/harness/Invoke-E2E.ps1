#Requires -Version 7.0
<#
.SYNOPSIS
  Run the provider's acceptance tests against the dind swarm harness.

.DESCRIPTION
  harness-up -> TF_ACC=1 + hosts from test/harness/.env -> (harness-swarm-init
  with -SwarmInit) ->
  `go test ./internal/provider/ -run <Run> [-skip <Skip>] -count=1 -v -timeout <Timeout>`
  from the repository root, full output tee'd to -Log -> harness-down (in a
  finally block, unless -KeepUp). Exits with go test's exit code (1 if the
  harness could not be brought up).

.PARAMETER Run
  go test -run regex. Default 'TestAccE2E' (the image -> service chain).
  Use 'TestAcc' for every acceptance test.

.PARAMETER Skip
  go test -skip regex (empty: none). Invoke-Build TestAcc passes the swarm
  test regex here for the plain pass, so swarm-only tests run once, in the
  -SwarmInit pass, instead of skipping in the plain one.

.PARAMETER Timeout
  go test -timeout. Default '30m'.

.PARAMETER Log
  File receiving the full test output. Relative paths are resolved against
  the repository root. Default test/harness/last-e2e.log.

.PARAMETER SwarmInit
  After harness-up, run scripts/harness-swarm-init.ps1: `docker swarm init
  --advertise-addr <E2E_ADVERTISE_ADDR>` on the harness manager (never on the
  host daemon), join worker4 as a ready worker, and enable the tfacc CSI
  plugin on the manager. Needed by the tests that expect DOCKER_HOST to
  already be a swarm manager (service, stack, secret, config, swarm_node,
  node/nodes/swarm_tokens data sources, node actions, cluster volumes). Leave
  it off for TestAccE2E and TestAccSwarmInit, which need a manager outside any
  swarm.

.PARAMETER PodmanRootless
  Like -Podman, but DOCKER_HOST points at the node's rootless service (user `podman`, uid 1000;
  tcp://127.0.0.1:12389, TF_ACC_PODMAN_ROOTLESS_HOST) instead of the rootful one.
.PARAMETER Podman
  Also start the opt-in Podman node (compose profile `podman`, HARNESS_PODMAN=1; tcp://127.0.0.1:12388, exported as
  TF_ACC_PODMAN_HOST) and run the tests against it: DOCKER_HOST is pointed at the Podman node after harness-up (the
  harness manager is still brought up, it hosts the registry and the mirror). Used by Invoke-Build PodmanMatrix; not
  combinable with -SwarmInit (Podman has no Swarm mode).

.PARAMETER Script
  Run this PowerShell script (pwsh -NoProfile -File <Script> <ScriptArgs>)
  instead of go test, with the same harness lifecycle, environment (.env
  loaded, TF_ACC=1, the DOCKER_HOST safety check) and log handling; its exit
  code becomes Invoke-E2E's. Relative paths resolve against the repository
  root. -Run, -Skip and -Timeout are ignored. Used by Invoke-Build
  ExampleTests (Pester) and PairwiseTest.

.PARAMETER ScriptArgs
  Arguments passed to -Script.

.PARAMETER KeepUp
  Leave the harness running afterwards (tear it down later with
  test/harness/scripts/harness-down.ps1).

.EXAMPLE
  pwsh -NoProfile -File test/harness/Invoke-E2E.ps1
.EXAMPLE
  pwsh -NoProfile -File test/harness/Invoke-E2E.ps1 -Run TestAcc -Timeout 60m -Log test/harness/last-acc.log
.EXAMPLE
  pwsh -NoProfile -File test/harness/Invoke-E2E.ps1 -SwarmInit -Run 'TestAcc(Service|Stack|Secret|DockerConfig|SwarmTokens|Node_|Nodes_|SwarmNode)' -Log test/harness/last-acc-swarm.log
#>
[CmdletBinding()]
param(
    [string]$Run = 'TestAccE2E',
    [string]$Skip = '',
    [string]$Timeout = '30m',
    [string]$Log = 'test/harness/last-e2e.log',
    [switch]$KeepUp,
    [switch]$SwarmInit,
    [switch]$Podman,
    [switch]$PodmanRootless,
    [string]$Script = '',
    [string[]]$ScriptArgs = @()
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$HarnessDir = $PSScriptRoot
$RepoRoot   = (Resolve-Path (Join-Path $HarnessDir '../..')).Path
$EnvFile    = Join-Path $HarnessDir '.env'
$UpScript   = Join-Path $HarnessDir 'scripts/harness-up.ps1'
$DownScript = Join-Path $HarnessDir 'scripts/harness-down.ps1'
$SwarmScript = Join-Path $HarnessDir 'scripts/harness-swarm-init.ps1'
$LogPath    = if ([System.IO.Path]::IsPathRooted($Log)) { $Log } else { Join-Path $RepoRoot $Log }

# Pre-flight: fail fast, before touching compose or .env, if the host daemon is down.
if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
    Write-Error 'Invoke-E2E: the docker CLI is not on PATH.' -ErrorAction Continue
    exit 1
}
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Error 'Invoke-E2E: go is not on PATH.' -ErrorAction Continue
    exit 1
}
$savedDockerHost = $env:DOCKER_HOST
if ($savedDockerHost -eq 'tcp://127.0.0.1:12375') { $env:DOCKER_HOST = $null }  # stale harness value
. (Join-Path $HarnessDir 'scripts/HarnessDocker.ps1')
$dockerState = Ensure-HarnessDocker
if (-not $dockerState.Ok) {
    $env:DOCKER_HOST = $savedDockerHost
    Write-Host ('Invoke-E2E: the Docker daemon is not reachable (`docker info` failed). Start Docker Desktop / dockerd and retry. Nothing was started.' + $(if ($dockerState.Detail) { ' ' + $dockerState.Detail } else { '' })) -ForegroundColor Red
    exit 1
}

if ($PodmanRootless) { $Podman = [switch]$true }
if ($Podman -and $SwarmInit) { Write-Error 'Invoke-E2E: -Podman and -SwarmInit cannot be combined (Podman has no Swarm mode).'; exit 1 }
if ($Podman) { $env:HARNESS_PODMAN = '1' }

$testExit = 1
$upAttempted = $false
try {
    $upAttempted = $true
    & $UpScript

    # Load hosts from .env (export NAME=value lines) into this process.
    if (-not (Test-Path -LiteralPath $EnvFile)) {
        throw "Invoke-E2E: harness-up did not write $EnvFile"
    }
    foreach ($line in Get-Content -LiteralPath $EnvFile) {
        if ($line -match '^\s*export\s+([A-Za-z_][A-Za-z0-9_]*)=(.*)$') {
            Set-Item -Path "Env:$($Matches[1])" -Value $Matches[2].Trim().Trim('"', "'")
        }
    }
    # Safety: acceptance tests create containers and swarms; only ever run
    # them against the disposable harness manager, never the host daemon.
    if ($env:DOCKER_HOST -ne 'tcp://127.0.0.1:12375' -and -not ($Podman -and ($env:DOCKER_HOST -eq $env:TF_ACC_PODMAN_HOST -or $env:DOCKER_HOST -eq $env:TF_ACC_PODMAN_ROOTLESS_HOST))) {
        throw "Invoke-E2E: refusing to run: DOCKER_HOST is '$env:DOCKER_HOST', not the harness manager"
    }
    if ($Podman) {
        # The disposable Podman node stands in for the daemon under test; the manager stays up for the registry.
        if (-not $env:TF_ACC_PODMAN_HOST) { throw 'Invoke-E2E: -Podman, but harness-up did not export TF_ACC_PODMAN_HOST' }
        $env:DOCKER_HOST = $env:TF_ACC_PODMAN_HOST
        if ($PodmanRootless) {
            if (-not $env:TF_ACC_PODMAN_ROOTLESS_HOST) { throw 'Invoke-E2E: -PodmanRootless, but harness-up did not export TF_ACC_PODMAN_ROOTLESS_HOST' }
            $env:DOCKER_HOST = $env:TF_ACC_PODMAN_ROOTLESS_HOST
        }
    }
    if ($SwarmInit) {
        & $SwarmScript
    }
    $env:TF_ACC = '1'

    $logDir = Split-Path -Parent $LogPath
    if ($logDir -and -not (Test-Path -LiteralPath $logDir)) { New-Item -ItemType Directory -Path $logDir -Force | Out-Null }

    if ($Script) {
        $scriptPath = if ([System.IO.Path]::IsPathRooted($Script)) { $Script } else { Join-Path $RepoRoot $Script }
        $exe = 'pwsh'
        $goArgs = @('-NoProfile', '-File', $scriptPath) + $ScriptArgs
    } else {
        $exe = 'go'
        $goArgs = @('test', './internal/provider/', '-run', $Run)
        if ($Skip) { $goArgs += @('-skip', $Skip) }
        $goArgs += @('-count=1', '-v', '-timeout', $Timeout)
    }
    Write-Host "Invoke-E2E: $exe $($goArgs -join ' ')  (log: $LogPath)"
    Push-Location $RepoRoot
    try {
        # go writes to stderr too; do not let that trip ErrorActionPreference=Stop.
        $ErrorActionPreference = 'Continue'
        & $exe @goArgs 2>&1 |
            ForEach-Object { "$_" } |
            Tee-Object -FilePath $LogPath
        $testExit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = 'Stop'
        Pop-Location
    }
    Write-Host "Invoke-E2E: $(if ($Script) { 'script' } else { 'go test' }) exit code $testExit"
} catch {
    Write-Host "Invoke-E2E: $($_.Exception.Message)" -ForegroundColor Red
    $testExit = 1
} finally {
    if ($upAttempted -and -not $KeepUp) {
        try {
            & $DownScript
        } catch {
            Write-Warning "Invoke-E2E: harness-down: $($_.Exception.Message)"
        }
    } elseif ($KeepUp) {
        Write-Host "Invoke-E2E: -KeepUp set; harness left running. Tear down with: pwsh -NoProfile -File `"$DownScript`""
    }
}
exit $testExit
