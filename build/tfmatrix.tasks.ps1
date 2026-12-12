# TerraformMatrix: the provider's smoke set against older Terraform CLIs (the newest patch of 1.9, 1.10, 1.11 and 1.13).
# Dot-sourced by terraform-provider-docker.build.ps1. Not part of the default task, PreRelease or CI (it needs the
# harness, the network and up to 45 minutes: cap 45 minutes in all, 15 minutes per version). The verification rows
# terraform.works-on-terraform-older-than-1-10 and its siblings record its result through
# reference/verification/verification.py --record.
#
# Unlike EngineMatrix, a smoke test that needs a newer Terraform must SKIP by tfversion, and that skip is not a failure.
# Each version runs the common smoke set plus its own extras ($TfMatrixExtra): the 1.10 and 1.11 features on their floor
# versions, and on 1.9.x the checks that Terraform refuses an ephemeral block and that a tfversion skip is detected.
# status=pass: no failed test, at least one passed test, every skip is a tfversion skip (noted as "needs >= X"), every
# extra test of the version passed (the Swarm ones in their own -SwarmInit pass, same time limit as the plain pass) (a skip of one is a failure), and on 1.9.x the skip-detection test was skipped by tfversion.
# status=fail: anything else (a failed test, a non-tfversion skip, nothing passed, a timeout, no output).
# status=skip-only: every smoke test skipped by tfversion and none passed.

# Pinned in reference/SOURCES.md (PinCheck).
$TfMatrixVersions = '1.9.8', '1.10.5', '1.11.4', '1.13.5'

# The same smoke set as EngineMatrix (copied so this file does not depend on the order of dot-sourcing).
$TfMatrixSmoke = @(
    'TestAccConnectVerify_minAPIVersionFloor', 'TestAccConnectVerify_apiVersionPin',
    'TestAccContainer_basic', 'TestAccNetwork_basic', 'TestAccVolume_basic', 'TestAccImagePull', 'TestAccComposeLocal'
)

# Extras per version. Pass: must PASS on that version (plain pass). SkipDetect: must be reported --- SKIP with a tfversion reason.
# Swarm: run alone in a second Invoke-E2E -SwarmInit pass (a swarm manager) and must PASS there; a skip is a failure.
$TfMatrixExtra = @{
    '1.9.8'  = @{ Pass = @('TestAccTfFloor_ephemeralRejectedOnOldTerraform'); SkipDetect = @('TestAccTfFloor_skippedByTfversion') }
    '1.10.5' = @{ Pass = @('TestAccTfFloor_ephemeral') }
    '1.11.4' = @{ Pass = @('TestAccTfFloor_ephemeral'); Swarm = @('TestAccTfFloor_writeOnly') }
    '1.13.5' = @{ Pass = @('TestAccTfFloor_ephemeral'); Swarm = @('TestAccTfFloor_writeOnly') }
}

Import-Module (Join-Path $PSScriptRoot 'TfMatrix.psm1') -Force

# One Invoke-E2E pass with a hard time limit: a stuck run fails its row (and its process tree is killed) instead of hanging the matrix.
function Invoke-TfMatrixPass {
    param([string]$Harness, [string]$Regex, [string]$Console, [string]$ErrLog, [string]$GoLog, [int]$LimitMin, [switch]$SwarmInit)
    $e2eArgs = @('-NoProfile', '-File', (Join-Path $Harness 'Invoke-E2E.ps1'))
    if ($SwarmInit) { $e2eArgs += '-SwarmInit' }
    $e2eArgs += @('-Run', $Regex, '-Timeout', '12m', '-Log', $GoLog)
    $proc = Start-Process -FilePath 'pwsh' -PassThru -NoNewWindow -RedirectStandardOutput $Console -RedirectStandardError $ErrLog -ArgumentList $e2eArgs
    $timedOut = -not $proc.WaitForExit($LimitMin * 60 * 1000)
    if ($timedOut) {
        & taskkill.exe /PID $proc.Id /T /F *> $null
        $proc.WaitForExit(30000) | Out-Null
        $exit = 124
    } else { $exit = $proc.ExitCode }
    $goText = if (Test-Path -LiteralPath $GoLog) { @(Get-Content -LiteralPath $GoLog) } else { @() }
    [pscustomobject]@{ Parsed = (ConvertFrom-TfMatrixGoLog -GoText $goText); Exit = $exit; TimedOut = $timedOut; HaveOutput = [bool]$goText }
}

# Synopsis: The smoke set under Terraform 1.9.8, 1.10.5, 1.11.4 and 1.13.5 (HARNESS_TF_VERSION); one result line per version under test/harness/.logs/tfmatrix.
task TerraformMatrix {
    $harness = Join-Path $BuildRoot 'test/harness'
    $outDir = Join-Path $harness '.logs/tfmatrix'
    $null = New-Item -ItemType Directory -Force $outDir
    $results = Join-Path $outDir 'results.txt'
    Set-Content -LiteralPath $results -Value @() -Encoding utf8

    # Hard time limit per version, minutes (TFMATRIX_LIMIT_MIN overrides). TFMATRIX_ONLY keeps only the versions containing that text.
    $limitMin = if ($env:TFMATRIX_LIMIT_MIN) { [int]$env:TFMATRIX_LIMIT_MIN } else { 15 }
    $versions = @($TfMatrixVersions)
    if ($env:TFMATRIX_ONLY) { $versions = @($versions | Where-Object { $_ -like "*$($env:TFMATRIX_ONLY)*" }) }
    $savedTf = $env:HARNESS_TF_VERSION
    try {
        foreach ($ver in $versions) {
            $started = Get-Date
            $runRegex = '^(' + ((Get-TfMatrixTestList -Version $ver -Smoke $TfMatrixSmoke -Extra $TfMatrixExtra).Plain -join '|') + ')$'
            $console = Join-Path $outDir "$ver.console.log"
            $errLog = Join-Path $outDir "$ver.console.err.log"
            $goLog = Join-Path $outDir "$ver.go.log"
            Write-Build Cyan "TerraformMatrix: terraform $ver"
            $env:HARNESS_TF_VERSION = $ver
            $plain = Invoke-TfMatrixPass -Harness $harness -Regex $runRegex -Console $console -ErrLog $errLog -GoLog $goLog -LimitMin $limitMin
            $swarm = $null
            $list = Get-TfMatrixTestList -Version $ver -Smoke $TfMatrixSmoke -Extra $TfMatrixExtra
            if ($list.ExtraSwarm.Count) {
                # Always leave the harness down between the passes, whatever Invoke-E2E did.
                & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
                $swRegex = '^(' + ($list.ExtraSwarm -join '|') + ')$'
                $swarm = Invoke-TfMatrixPass -Harness $harness -Regex $swRegex -Console (Join-Path $outDir "$ver.swarm.console.log") `
                    -ErrLog (Join-Path $outDir "$ver.swarm.console.err.log") -GoLog (Join-Path $outDir "$ver.swarm.go.log") -LimitMin $limitMin -SwarmInit
            }
            $verdictArgs = @{}
            if ($swarm) { $verdictArgs = @{ ParsedSwarm = $swarm.Parsed; ExitSwarm = $swarm.Exit; TimedOutSwarm = $swarm.TimedOut; HaveOutputSwarm = $swarm.HaveOutput } }
            $installed = ''
            $m = Select-String -LiteralPath $console -Pattern '^Terraform (\S+) at ' | Select-Object -First 1
            if ($m) { $installed = $m.Matches[0].Groups[1].Value }
            $verdict = Get-TfMatrixVerdict -Version $ver -Smoke $TfMatrixSmoke -Extra $TfMatrixExtra -Parsed $plain.Parsed -Exit $plain.Exit -TimedOut $plain.TimedOut `
                -HaveOutput $plain.HaveOutput -InstalledTf $installed -LimitMin $limitMin -ConsoleName (Split-Path -Leaf $console) -GoLogName (Split-Path -Leaf $goLog) @verdictArgs
            $status = $verdict.Status
            $note = $verdict.Note
            $secs = [int]((Get-Date) - $started).TotalSeconds
            $line = "terraform=$ver status=$status seconds=$secs note=$note"
            Add-Content -LiteralPath $results -Value $line -Encoding utf8
            Write-Build ($(if ($status -eq 'pass') { 'Green' } else { 'Red' })) $line
            # Always leave the harness down before the next version, whatever Invoke-E2E did.
            & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
        }
    } finally {
        if ($null -ne $savedTf) { $env:HARNESS_TF_VERSION = $savedTf } else { Remove-Item Env:HARNESS_TF_VERSION -ErrorAction Ignore }
        & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
    }
    Write-Build White "TerraformMatrix results: $results"
    Get-Content -LiteralPath $results | ForEach-Object { Write-Build White $_ }
    # A failing version does not fail the task: the result lines are the product, and the matrix keeps going.
}
