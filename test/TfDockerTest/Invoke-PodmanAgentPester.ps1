#Requires -Version 7.0
<#
.SYNOPSIS
  Run examples/guides/agent-on-podman/agent-on-podman.podman-test.ps1 (Pester) against the harness Podman node.
  Started by Invoke-Build PodmanAgentTest through test/harness/Invoke-E2E.ps1 -Script (-Podman or -PodmanRootless), so
  DOCKER_HOST is the Podman endpoint and TF_ACC and the harness variables are already set.
#>
[CmdletBinding()]
param([string]$OutputXml, [string]$Mode = 'rootful')
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$pester = Get-Module -ListAvailable Pester | Where-Object { $_.Version.Major -ge 5 } | Sort-Object Version -Descending | Select-Object -First 1
if (-not $pester) { Write-Host 'Install Pester 5 (Install-Module Pester -MinimumVersion 5.0 -Scope CurrentUser).' -ForegroundColor Red; exit 1 }
Import-Module $pester.Path -Force
Import-Module (Join-Path $PSScriptRoot 'TfDockerTest.psd1') -Force
# Only the harness Podman endpoints are allowed here (the module's own guard is for the dind manager).
if ($env:DOCKER_HOST -notin @($env:TF_ACC_PODMAN_HOST, $env:TF_ACC_PODMAN_ROOTLESS_HOST) -or -not $env:DOCKER_HOST) {
    Write-Host "Invoke-PodmanAgentPester: refusing: DOCKER_HOST '$env:DOCKER_HOST' is not a harness Podman endpoint." -ForegroundColor Red; exit 1
}
$env:TPD_EXAMPLE_ALLOW_HOST = '1'
$env:PODMAN_AGENT_MODE = $Mode
$mirror = Initialize-TfProviderMirror
Write-Host "Invoke-PodmanAgentPester: mode $Mode, DOCKER_HOST $env:DOCKER_HOST, provider mirror $($mirror.Dir), terraform $(Get-TfTerraformPath), Pester $($pester.Version)"
& docker version --format 'podman server {{.Server.Version}} api {{.Server.APIVersion}}'
& docker info --format 'rootless={{.Host.Security.Rootless}}' 2>&1 | ForEach-Object { "$_" }
$cfg = New-PesterConfiguration
$cfg.Run.Path = Join-Path $repo 'examples/guides/agent-on-podman/agent-on-podman.podman-test.ps1'
$cfg.Run.PassThru = $true
$cfg.Output.Verbosity = 'Detailed'
if ($OutputXml) { $cfg.TestResult.Enabled = $true; $cfg.TestResult.OutputFormat = 'NUnitXml'; $cfg.TestResult.OutputPath = $OutputXml }
$r = Invoke-Pester -Configuration $cfg
exit $(if ($r.FailedCount -gt 0 -or $r.Result -ne 'Passed') { 1 } else { 0 })
