#Requires -Version 7.0
<#
.SYNOPSIS
  Upgrade test: a configuration applied with the released provider (public registry) must plan EMPTY, and destroy
  cleanly, with the working tree's build. Started by Invoke-Build UpgradeTest through test/harness/Invoke-E2E.ps1
  -Script (DOCKER_HOST and TF_ACC are then set); -DryRun needs no harness (Invoke-Build UpgradeValidate).

.DESCRIPTION
  Per type (one folder with a main.tf under test/upgrade/<type>/):
    1. terraform init with required_providers version = <From> and NO mirror: the provider comes from the public
       registry (the CLI configuration is a plain direct installation). The provider host is DOCKER_HOST (the harness
       manager).
    2. terraform apply with <From>.
    3. The version constraint is switched to the working tree's build (the local filesystem mirror of TfDockerTest,
       version 99.0.0 unless TPD_MIRROR_VERSION) and terraform init -upgrade rewrites the lock file; the lock file is
       checked to pin the mirror build.
    4. terraform plan -detailed-exitcode must exit 0. Anything else is a FINDING about <From> -> next: the exact plan is
       written to the result line and the log. Nothing is applied, refreshed or ignored before this plan.
    5. terraform destroy must succeed and no object created since the baseline may remain on the daemon.
  Before the baseline snapshot every image the type's configuration uses (scanned from main.tf, see Get-UpgradeImages)
  is pulled on the daemon, so an implicit pull by the engine (compose, service) can never count as a leftover; those
  images are part of the baseline. Any other leftover (container, network, volume, image not pre-pulled, service,
  secret, config, plugin) fails the type.
  A failing type never stops the others. One result line per type is appended to -ResultsFile:
    <type> pass | <type> FAIL <step>: <message>   (followed by the exact diff, each line indented by four spaces)
  When a type fails the leftover check, the control (below) is run for that type automatically and the FAIL line ends
  with "(also on <From>: ...)" (the released version leaves leftovers too: not a regression), "(upgrade only: ...)"
  (clean on <From>; a finding about the upgrade) or "(control failed differently: ...)".

  -Control: run each type on the released version ALONE (init from the public registry, apply, destroy, same pre-pull,
  same leftover check; no provider switch, no plan). Lines have the same format; a FAIL is then by definition not an
  upgrade finding. Invoke-Build UpgradeControl.

  -DryRun (no harness, no daemon): per type, terraform init + validate of the configuration against the mirror build,
  and against <From> from the public registry unless TPD_UPGRADE_OFFLINE=1.

.PARAMETER Pass
  plain (docker_container, docker_network, docker_volume, docker_image, docker_compose) or swarm (docker_service,
  docker_secret, docker_config). Needs the -SwarmInit harness for swarm.
.PARAMETER Types
  Comma-separated subset of the pass's types.
.PARAMETER Control
  Control run: released version alone, apply then destroy, leftover check.
.PARAMETER From
  The released version to upgrade from (default TPD_UPGRADE_FROM, else 0.3.0).
#>
[CmdletBinding()]
param(
    [ValidateSet('plain', 'swarm', 'all')][string]$Pass = 'plain',
    [string]$Types,
    [string]$ResultsFile,
    [string]$LogDir,
    [string]$From = $(if ($env:TPD_UPGRADE_FROM) { $env:TPD_UPGRADE_FROM } else { '0.3.0' }),
    [int]$TimeoutMinutes = $(if ($env:TPD_UPGRADE_TIMEOUT_MIN) { [int]$env:TPD_UPGRADE_TIMEOUT_MIN } else { 8 }),
    [switch]$DryRun,
    [switch]$Control
)
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$mod = Import-Module (Join-Path $repo 'test/TfDockerTest') -Force -PassThru

$passTypes = @{
    plain = @('docker_container', 'docker_network', 'docker_volume', 'docker_image', 'docker_compose')
    swarm = @('docker_service', 'docker_secret', 'docker_config')
}
$selected = if ($Pass -eq 'all') { @($passTypes.plain) + @($passTypes.swarm) } else { @($passTypes[$Pass]) }
if ($Types) {
    $want = @($Types -split ',' | ForEach-Object { $_.Trim() } | Where-Object { $_ })
    $selected = @($selected | Where-Object { $_ -in $want })
}
if (-not $selected.Count) { Write-Host "upgrade: no type selected in pass '$Pass'."; exit 0 }
if ($DryRun) { $env:TPD_EXAMPLE_DRYRUN = '1' }
if ($DryRun -and $Control) { throw '-Control and -DryRun cannot be combined.' }

$work = if ($env:TPD_UPGRADE_WORK) { $env:TPD_UPGRADE_WORK } else { Join-Path $repo 'test/harness/.work/upgrade' }
if (-not $LogDir) { $LogDir = Join-Path $repo 'test/harness/.logs/upgrade' }
$null = New-Item -ItemType Directory -Force $work, $LogDir
if (-not $ResultsFile) { $ResultsFile = Join-Path $LogDir 'results.txt' }

function Write-UpgradeResult([string]$Type, [string]$Status, [string]$Message, [string[]]$Detail) {
    $line = if ($Status -eq 'pass') { "$Type pass" } else { "$Type FAIL $Message" }
    $lines = @($line) + @($Detail | Where-Object { $null -ne $_ } | Select-Object -First 250 | ForEach-Object { "    $_" })
    Add-Content -LiteralPath $ResultsFile -Value $lines
    Write-Host ($lines -join "`n")
}

# The version.tf the test writes; main.tf carries only the resources.
function Write-VersionsTf([string]$Dir, [string]$Version) {
    $text = @"
# Written by test/upgrade/upgrade.tests.ps1.
terraform {
  required_providers {
    docker = {
      source  = "JerryBalmer1/docker"
      version = "$Version"
    }
  }
}

variable "docker_host" {
  type = string
}

provider "docker" {
  host = var.docker_host
}
"@
    [IO.File]::WriteAllText((Join-Path $Dir 'versions.tf'), $text)
}

# CLI configuration with no mirror and no override: every provider, ours included, from its registry.
function New-DirectConfig([string]$Path) {
    [IO.File]::WriteAllText($Path, "# Generated by test/upgrade/upgrade.tests.ps1: public registry only.`nprovider_installation {`n  direct {}`n}`n")
    $Path
}

# Sets the TfDockerTest module's example deadline (terraform running past it is killed, exit 124).
function Set-TfDeadline($When) { & $mod { param($w) $script:TfDeadline = $w } $When }

function Get-ErrorText([string[]]$Output) {
    $lines = @($Output | Where-Object { $_ -and $_.Trim() })
    $i = 0
    for (; $i -lt $lines.Count; $i++) { if ($lines[$i] -match '^\s*(│\s*)?Error:') { break } }
    if ($i -lt $lines.Count) { return ($lines[$i..([Math]::Min($i + 12, $lines.Count - 1))] | ForEach-Object { $_.Trim() }) -join ' | ' }
    ($lines | Select-Object -Last 10 | ForEach-Object { $_.Trim() }) -join ' | '
}

# Images a type's configuration uses, scanned from its main.tf: docker_image `name = "ref"`, `image = "ref"` and compose
# `image: ref` lines; `$${VAR}` (HCL-escaped compose interpolation) is resolved from a `VAR = "value"` assignment in the
# same file. References that stay dynamic (a resource attribute, an unresolved variable) are skipped: the resource that
# defines them is scanned instead. $UpgradeExtraImages lists images pulled implicitly in a way no scan can see.
$UpgradeExtraImages = @{}   # type -> @('repo:tag', ...)
function Get-UpgradeImages([string]$Type) {
    $text = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot "$Type/main.tf")
    $vars = @{}
    foreach ($m in [regex]::Matches($text, '\b([A-Za-z_]\w*)\s*=\s*"([^"$]*)"')) { if (-not $vars.ContainsKey($m.Groups[1].Value)) { $vars[$m.Groups[1].Value] = $m.Groups[2].Value } }
    $refs = [System.Collections.Generic.List[string]]::new()
    $add = {
        param($r)
        $r = $r.Trim().Trim('"', "'")
        $r = [regex]::Replace($r, '\$\$?\{(\w+)\}', { param($mm) if ($vars.ContainsKey($mm.Groups[1].Value)) { $vars[$mm.Groups[1].Value] } else { $mm.Value } })
        if ($r -and $r -notmatch '[${}\s]' -and $r -match '^[\w.\-/:@]+$') { $refs.Add($r) }
    }
    $isImageResource = $false
    foreach ($line in ($text -split "`n")) {
        if ($line -match '^\s*resource\s+"(\w+)"') { $isImageResource = ($Matches[1] -eq 'docker_image') }
        if ($isImageResource -and $line -match '^\s*name\s*=\s*(".*")\s*$') { & $add $Matches[1] }
        elseif ($line -match '^\s*image\s*=\s*(".*")\s*$') { & $add $Matches[1] }
        elseif ($line -match '^\s*image:\s*(\S+)\s*$') { & $add $Matches[1] }
    }
    @($refs) + @($UpgradeExtraImages[$Type]) | Where-Object { $_ } | Select-Object -Unique
}

# Pulls each reference on the harness daemon (no-op when present); fails when the pull errors or the image is absent after.
function Install-UpgradeImages([string[]]$Refs, [string]$LogFile) {
    foreach ($ref in $Refs) {
        $name = $ref; $tag = ''
        if ($ref -notmatch '@') {
            $slash = $ref.LastIndexOf('/'); $colon = $ref.LastIndexOf(':')
            if ($colon -gt $slash) { $name = $ref.Substring(0, $colon); $tag = $ref.Substring($colon + 1) } else { $tag = 'latest' }
        }
        $q = @{ fromImage = $name }
        if ($tag) { $q.tag = $tag }
        $r = Invoke-DockerApi -Method POST -Path '/images/create' -Query $q
        $raw = "$($r.Raw)"
        if ($r.StatusCode -ge 400 -or $raw -match '"error"') { throw [System.Exception]::new("pre-pull of $ref failed: $($raw.Substring(0, [Math]::Min(300, $raw.Length)))") }
        $chk = Invoke-DockerApi -Path ('/images/' + $ref + '/json')
        if ($chk.StatusCode -ge 400) { throw [System.Exception]::new("pre-pull of $ref did not leave the image on the daemon (HTTP $($chk.StatusCode))") }
        Add-Content -LiteralPath $LogFile -Value "### pre-pulled $ref"
    }
}

$mirror = Initialize-TfProviderMirror
$direct = New-DirectConfig (Join-Path $work 'direct.tfrc')
$mirrorRc = New-TfMirrorConfig -ProvidersDir $mirror.Providers -Path (Join-Path $work 'mirror.tfrc')
$mode = if ($Control) { 'control (released version only)' } else { 'upgrade' }
Write-Host "upgrade ($mode): from $From (public registry) to the working tree build $($mirror.Version) (mirror $($mirror.Dir)), terraform $(Get-TfTerraformPath), pass $Pass$(if ($DryRun) { ' (dry run)' })"

$envSaved = @{}
foreach ($n in 'TF_CLI_CONFIG_FILE', 'TF_IN_AUTOMATION', 'TF_INPUT', 'CHECKPOINT_DISABLE') { $envSaved[$n] = [Environment]::GetEnvironmentVariable($n) }
$env:TF_IN_AUTOMATION = '1'; $env:TF_INPUT = '0'; $env:CHECKPOINT_DISABLE = '1'
$dockerHost = if ($DryRun) { 'tcp://127.0.0.1:12375' } else { $env:DOCKER_HOST }
$failed = 0

# One type end to end; returns @{ Problem; Detail }. -Control: released version alone (apply, destroy, leftover check).
function Invoke-UpgradeType([string]$type, [switch]$Control) {
    $src = Join-Path $PSScriptRoot $type
    $dir = Join-Path $work ("$type-" + [IO.Path]::GetRandomFileName().Replace('.', ''))
    $log = Join-Path $LogDir $(if ($Control) { "$type.control.log" } else { "$type.log" })
    Set-Content -LiteralPath $log -Value "# $(if ($Control) { 'control' } else { 'upgrade' }) $type from $From$(if (-not $Control) { " to $($mirror.Version)" })  $(Get-Date -Format o)"
    $null = New-Item -ItemType Directory -Force $dir
    Copy-Item -LiteralPath (Join-Path $src 'main.tf') -Destination $dir
    $varArgs = @('-var', "docker_host=$dockerHost")
    $script:step = 'setup'
    $applied = $false; $baseline = $null; $problem = $null; $detail = @()
    try {
        Set-TfDeadline (Get-Date).AddMinutes($TimeoutMinutes)
        $run = {
            param([string]$Label, [string[]]$TfArgs, [int[]]$Ok = @(0))
            $script:step = $Label
            $r = if ($TfArgs[0] -eq 'init') { Invoke-TfInit -WorkingDir $dir -Arguments $TfArgs -LogFile $log } else { Invoke-TfCli -WorkingDir $dir -Arguments $TfArgs -LogFile $log }
            if ($r.ExitCode -notin $Ok) { throw [System.Exception]::new("exit $($r.ExitCode): $(Get-ErrorText $r.Output)") }
            Assert-NoContractDrop -Output $r.Output -Label $Label
            $r
        }

        if ($DryRun) {
            # Validate the configuration against the working tree's build, and against the released provider.
            Write-VersionsTf $dir $mirror.Version
            $env:TF_CLI_CONFIG_FILE = $mirrorRc
            $null = & $run 'init (working tree)' @('init', '-input=false', '-no-color')
            Assert-TfLockFile -WorkingDir $dir -Mirror $mirror
            $null = & $run 'validate (working tree)' @('validate', '-no-color')
            if ($env:TPD_UPGRADE_OFFLINE -ne '1') {
                $dir2 = Join-Path $work ("$type-rel-" + [IO.Path]::GetRandomFileName().Replace('.', ''))
                $null = New-Item -ItemType Directory -Force $dir2
                Copy-Item -LiteralPath (Join-Path $src 'main.tf') -Destination $dir2
                Write-VersionsTf $dir2 $From
                $env:TF_CLI_CONFIG_FILE = $direct
                $savedDir = $dir; $dir = $dir2
                try {
                    $null = & $run "init ($From, public registry)" @('init', '-input=false', '-no-color')
                    $null = & $run "validate ($From)" @('validate', '-no-color')
                } finally { $dir = $savedDir; Remove-Item -LiteralPath $dir2 -Recurse -Force -ErrorAction Ignore }
            }
        } else {
            & $mod { param($h) Assert-HarnessHost $h } $env:DOCKER_HOST
            # Pre-pull what the configuration uses, then snapshot: those images are baseline, never a leftover.
            $script:step = 'pre-pull'
            Install-UpgradeImages @(Get-UpgradeImages $type) $log
            $baseline = Get-DockerSnapshot

            # 1-2. The released provider, from the public registry.
            Write-VersionsTf $dir $From
            $env:TF_CLI_CONFIG_FILE = $direct
            $null = & $run "init ($From, public registry)" @('init', '-input=false', '-no-color')
            $lock = (Get-Content -Raw -LiteralPath (Join-Path $dir '.terraform.lock.hcl')) -replace "`r", ''
            if ($lock -notmatch ('(?s)provider "registry\.terraform\.io/jerrybalmer1/docker" \{\s*version\s*=\s*"' + [regex]::Escape($From) + '"')) {
                throw [System.Exception]::new("the lock file does not pin registry.terraform.io/jerrybalmer1/docker at $From after init (the released provider was not installed)")
            }
            $applied = $true
            $null = & $run "apply ($From)" (@('apply', '-auto-approve', '-input=false', '-no-color') + $varArgs)

            if (-not $Control) {
            # 3. Switch to the working tree's build: new constraint, init -upgrade, lock file updated.
            Write-VersionsTf $dir $mirror.Version
            $env:TF_CLI_CONFIG_FILE = $mirrorRc
            $null = & $run 'init -upgrade (working tree)' @('init', '-upgrade', '-input=false', '-no-color')
            Assert-TfLockFile -WorkingDir $dir -Mirror $mirror

            # 4. The plan must be empty. Nothing ran in between: no refresh, no apply, no ignore_changes.
            $planFile = Join-Path $dir 'upgrade.tfplan'
            $p = & $run 'plan after upgrade' (@('plan', '-detailed-exitcode', '-input=false', '-no-color', "-out=$planFile") + $varArgs) @(0, 2)
            if ($p.ExitCode -eq 2) {
                $show = Invoke-TfCli -WorkingDir $dir -Arguments @('show', '-no-color', $planFile) -LogFile $log
                $detail = @($show.Output)
                $problem = 'plan after upgrade is not empty'
            }
            }
        }
    } catch {
        $problem = "$($script:step)`: $($_.Exception.Message)"
    } finally {
        Set-TfDeadline (Get-Date).AddMinutes(5)
        if ($applied) {
            # 5. Clean destroy with the working tree's build when the switch happened (control: the released version).
            try {
                $null = & $run 'destroy' (@('destroy', '-auto-approve', '-input=false', '-no-color') + $varArgs)
            } catch { $problem = if ($problem) { "$problem; destroy: $($_.Exception.Message)" } else { "destroy: $($_.Exception.Message)" } }
        }
        if ($baseline) {
            try {
                $now = Get-DockerSnapshot
                $left = foreach ($k in 'Containers', 'Networks', 'Volumes', 'Images', 'Services', 'Secrets', 'Configs', 'Plugins') {
                    @($now.$k | Where-Object { $_ -notin $baseline.$k } | ForEach-Object { "$k $_" })
                }
                if ($applied -and @($left).Count) {
                    $msg = "after destroy $(@($left).Count) object(s) created since the start remain on the daemon: $(@($left) -join ', ')"
                    $problem = if ($problem) { "$problem; $msg" } else { $msg }
                }
                $swept = @(Clear-DockerSnapshotDiff -Baseline $baseline)
                if ($swept.Count) { Add-Content -LiteralPath $log -Value "### sweep removed: $($swept -join ', ')" }
            } catch { $problem = if ($problem) { "$problem; sweep: $($_.Exception.Message)" } else { "sweep: $($_.Exception.Message)" } }
        }
        Set-TfDeadline $null
        Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction Ignore
    }
    [pscustomobject]@{ Problem = $problem; Detail = $detail }
}

foreach ($type in $selected) {
    $res = Invoke-UpgradeType $type -Control:$Control
    $problem = $res.Problem
    if ($problem -and -not $Control -and -not $DryRun -and $problem -match 'created since the start remain') {
        # Classify: does the released version alone leave the same objects?
        Write-Host "upgrade: $type failed the leftover check; running the control on $From alone"
        $ctl = Invoke-UpgradeType $type -Control
        $note = if (-not $ctl.Problem) { "(upgrade only: the control on $From is clean)" }
        elseif ($ctl.Problem -match 'created since the start remain') { "(also on $From`: the control leaves leftovers too)" }
        else { "(control failed differently: $($ctl.Problem))" }
        $problem = "$problem $note"
    }
    if ($problem) { $failed++; Write-UpgradeResult $type 'fail' $problem $res.Detail } else { Write-UpgradeResult $type 'pass' }
}

foreach ($n in $envSaved.Keys) { [Environment]::SetEnvironmentVariable($n, $envSaved[$n]) }
Write-Host ("UPGRADE pass={0} failed={1} total={2}" -f ($selected.Count - $failed), $failed, $selected.Count)
exit $(if ($failed) { 1 } else { 0 })
