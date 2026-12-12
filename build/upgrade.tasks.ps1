# UpgradeTest (v1-hardening Lane C): a configuration applied with the RELEASED provider (jerrybalmer1/docker 0.3.0 from the
# public registry) must plan empty, and destroy cleanly, with the working tree's build. Dot-sourced by
# terraform-provider-docker.build.ps1, so it shares that script's variables and helpers ($Harness, $BuildRoot, $TpdWork).
#
# test/upgrade/<type>/main.tf is one small configuration per type; test/upgrade/upgrade.tests.ps1 drives it through the
# TfDockerTest module: terraform init + apply with the released version (no mirror, host = the harness manager), then
# the version constraint is switched to the local filesystem mirror build, init -upgrade (lock file updated),
# terraform plan -detailed-exitcode must exit 0 (else the exact plan is reported), destroy, and nothing created since
# the start may remain on the daemon. No ignore_changes, no refresh or apply before the plan.
#
# Leftover check: every image the configuration uses (scanned from main.tf by the runner) is pre-pulled before the
# baseline snapshot, because removing a compose project or a service does not remove its image in Docker; an implicit
# pull can therefore never count as a leftover. Anything else created since the baseline and still there after destroy
# fails the type. When a type fails the leftover check the runner runs the control for it (below) and the result line
# ends "(also on <From>: ...)" or "(upgrade only: ...)", so a failure is classified from this task's output alone.
#
# UpgradeControl: every type on the released version ALONE (apply, destroy, same pre-pull and leftover check, no switch,
# no plan), result lines in test/harness/.logs/upgrade/control-results.txt, same line format as results.txt. A FAIL there
# is a property of the released provider or the harness, not of the upgrade. Same cap (45 minutes), in no gate list.
#
# Plain pass: docker_container, docker_network, docker_volume, docker_image, docker_compose (local mode).
# -SwarmInit pass: docker_service, docker_secret, docker_config. A failure is a finding about <released> -> next and is
# reported verbatim in test/harness/.logs/upgrade/results.txt (one line per type, the diff indented below a FAIL line).
#
# In $PreReleaseTasks, never in the default task (it needs the harness and the network). Run it through
# build/Invoke-Logged.ps1 with a cap of 45 minutes. It does not use the gate ledger: the ledger's gates are a fixed set in
# tools/ledger, and the released provider it compares against comes from the public registry, which no input hash can
# see; PreRelease runs it every time anyway ("a release never skips").
#
# Environment: TPD_UPGRADE_FROM (released version, default 0.3.0), TPD_UPGRADE_TIMEOUT_MIN (per type, default 8),
# TPD_UPGRADE_OFFLINE=1 (UpgradeValidate: skip the public-registry half), TPD_UPGRADE_TYPES (comma-separated subset).

$UpgradeRunner = Join-Path $BuildRoot 'test/upgrade/upgrade.tests.ps1'

# Runs both passes through the harness; -Control adds the runner's -Control switch and uses control-results.txt.
function Invoke-UpgradePasses([string]$Name, [string]$ResultsName, [switch]$Control) {
    $out = Join-Path $BuildRoot 'test/harness/.logs/upgrade'
    $null = New-Item -ItemType Directory -Force $out
    $results = Join-Path $out $ResultsName
    Set-Content -LiteralPath $results -Value @() -Encoding utf8
    $saved = @{ TPD_PROVIDER_MIRROR = $env:TPD_PROVIDER_MIRROR }
    # One provider build for both passes (the second reuses it through TPD_PROVIDER_MIRROR).
    $env:TPD_PROVIDER_MIRROR = Join-Path $out 'mirror'
    $codes = [ordered]@{}
    try {
        foreach ($pass in 'plain', 'swarm') {
            $log = Join-Path $out $(if ($Control) { "control-$pass.log" } else { "upgrade-$pass.log" })
            $scriptArgs = @('-Pass', $pass, '-ResultsFile', $results, '-LogDir', $out)
            if ($env:TPD_UPGRADE_TYPES) { $scriptArgs += @('-Types', $env:TPD_UPGRADE_TYPES) }
            if ($Control) { $scriptArgs += '-Control' }
            Write-Build Cyan "$Name $pass pass: results $results, log $log"
            $code = 0
            try {
                $global:LASTEXITCODE = 0
                if ($pass -eq 'swarm') { & $Harness -SwarmInit -Script $UpgradeRunner -ScriptArgs $scriptArgs -Log $log }
                else { & $Harness -Script $UpgradeRunner -ScriptArgs $scriptArgs -Log $log }
                $code = $LASTEXITCODE
            } catch { Write-Warning "$Name $pass pass: $_"; $code = 1 }
            $codes[$pass] = $code
        }
    } finally {
        foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
    }
    $lines = @(Get-Content -LiteralPath $results)
    foreach ($l in $lines) { Write-Build $(if ($l -match ' FAIL ') { 'Red' } elseif ($l -match '^\S+ pass$') { 'Green' } else { 'Gray' }) $l }
    $fails = @($lines | Where-Object { $_ -match '^\S+ FAIL ' })
    $err = @($codes.Keys | Where-Object { $codes[$_] })
    $what = if ($Control) { "(control: the released version alone; see $results)" } else { "(findings about the upgrade; see $results)" }
    assert (-not $fails.Count -and -not $err.Count) ("$Name`: $($fails.Count) type(s) failed" + $(if ($err.Count) { "; harness/script exit non-zero in pass(es): $($err -join ', ')" } else { '' }) + " $what")
    Write-Build Green "$Name`: every type $(if ($Control) { 'applied and destroyed cleanly on the released version' } else { 'planned empty and destroyed cleanly' }) ($results)"
}

# Synopsis: Upgrade test on the dind harness: configs applied with the released provider (public registry) must plan empty and destroy cleanly with the working tree's build; images pre-pulled before the baseline; a leftover failure is classified by an automatic control run; plain pass, then -SwarmInit pass; one line per type in test/harness/.logs/upgrade/results.txt. Cap 45 minutes.
task UpgradeTest {
    requires -Path $Harness, $UpgradeRunner
    Invoke-UpgradePasses 'UpgradeTest' 'results.txt'
}

# Synopsis: Control for UpgradeTest on the dind harness: each type on the released provider ALONE (apply, destroy, same pre-pull and leftover check, no switch, no plan); one line per type in test/harness/.logs/upgrade/control-results.txt. Cap 45 minutes.
task UpgradeControl {
    requires -Path $Harness, $UpgradeRunner
    Invoke-UpgradePasses 'UpgradeControl' 'control-results.txt' -Control
}

# Synopsis: UpgradeTest as a dry run, no harness: every test/upgrade/<type> configuration through terraform init + validate with the working tree's build and with the released provider (TPD_UPGRADE_OFFLINE=1 skips the registry half).
task UpgradeValidate {
    requires -Path $UpgradeRunner
    $out = Join-Path $BuildRoot 'test/harness/.logs/upgrade-validate'
    $null = New-Item -ItemType Directory -Force $out
    $results = Join-Path $out 'results.txt'
    Set-Content -LiteralPath $results -Value @() -Encoding utf8
    $ps = (Get-Process -Id $PID).Path
    $a = @('-NoProfile', '-File', $UpgradeRunner, '-Pass', 'all', '-DryRun', '-ResultsFile', $results, '-LogDir', $out)
    if ($env:TPD_UPGRADE_TYPES) { $a += @('-Types', $env:TPD_UPGRADE_TYPES) }
    exec { & $ps @a }
}
