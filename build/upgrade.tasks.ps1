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

# Synopsis: Upgrade test on the dind harness: configs applied with the released provider (public registry) must plan empty and destroy cleanly with the working tree's build; plain pass, then -SwarmInit pass; one line per type in test/harness/.logs/upgrade/results.txt. Cap 45 minutes.
task UpgradeTest {
    requires -Path $Harness, $UpgradeRunner
    $out = Join-Path $BuildRoot 'test/harness/.logs/upgrade'
    $null = New-Item -ItemType Directory -Force $out
    $results = Join-Path $out 'results.txt'
    Set-Content -LiteralPath $results -Value @() -Encoding utf8
    $saved = @{ TPD_PROVIDER_MIRROR = $env:TPD_PROVIDER_MIRROR }
    # One provider build for both passes (the second reuses it through TPD_PROVIDER_MIRROR).
    $env:TPD_PROVIDER_MIRROR = Join-Path $out 'mirror'
    $codes = [ordered]@{}
    try {
        foreach ($pass in 'plain', 'swarm') {
            $log = Join-Path $out "upgrade-$pass.log"
            $scriptArgs = @('-Pass', $pass, '-ResultsFile', $results, '-LogDir', $out)
            if ($env:TPD_UPGRADE_TYPES) { $scriptArgs += @('-Types', $env:TPD_UPGRADE_TYPES) }
            Write-Build Cyan "UpgradeTest $pass pass: results $results, log $log"
            $code = 0
            try {
                $global:LASTEXITCODE = 0
                if ($pass -eq 'swarm') { & $Harness -SwarmInit -Script $UpgradeRunner -ScriptArgs $scriptArgs -Log $log }
                else { & $Harness -Script $UpgradeRunner -ScriptArgs $scriptArgs -Log $log }
                $code = $LASTEXITCODE
            } catch { Write-Warning "UpgradeTest $pass pass: $_"; $code = 1 }
            $codes[$pass] = $code
        }
    } finally {
        foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
    }
    $lines = @(Get-Content -LiteralPath $results)
    foreach ($l in $lines) { Write-Build $(if ($l -match ' FAIL ') { 'Red' } elseif ($l -match '^\S+ pass$') { 'Green' } else { 'Gray' }) $l }
    $fails = @($lines | Where-Object { $_ -match '^\S+ FAIL ' })
    $err = @($codes.Keys | Where-Object { $codes[$_] })
    assert (-not $fails.Count -and -not $err.Count) ("UpgradeTest: $($fails.Count) type(s) failed" + $(if ($err.Count) { "; harness/script exit non-zero in pass(es): $($err -join ', ')" } else { '' }) + " (findings about the upgrade; see $results)")
    Write-Build Green "UpgradeTest: every type planned empty and destroyed cleanly ($results)"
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
