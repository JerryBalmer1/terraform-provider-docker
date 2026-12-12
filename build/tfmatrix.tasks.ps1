# TerraformMatrix: the provider's smoke set against older Terraform CLIs (the newest patch of 1.9, 1.10, 1.11 and 1.13).
# Dot-sourced by terraform-provider-docker.build.ps1. Not part of the default task, PreRelease or CI (it needs the
# harness, the network and up to 45 minutes: cap 45 minutes in all, 15 minutes per version). The verification rows
# terraform.works-on-terraform-older-than-1-10 and its siblings record its result through
# reference/verification/verification.py --record.
#
# Unlike EngineMatrix, a smoke test that needs a newer Terraform must SKIP by tfversion, and that skip is not a failure.
# status=pass: no failed test, at least one passed test, and every skip is a tfversion skip (noted as "needs >= X").
# status=fail: anything else (a failed test, a non-tfversion skip, nothing passed, a timeout, no output).
# status=skip-only: every smoke test skipped by tfversion and none passed.

# Pinned in reference/SOURCES.md (PinCheck).
$TfMatrixVersions = '1.9.8', '1.10.5', '1.11.4', '1.13.5'

# The same smoke set as EngineMatrix (copied so this file does not depend on the order of dot-sourcing).
$TfMatrixSmoke = @(
    'TestAccConnectVerify_minAPIVersionFloor', 'TestAccConnectVerify_apiVersionPin',
    'TestAccContainer_basic', 'TestAccNetwork_basic', 'TestAccVolume_basic', 'TestAccImagePull', 'TestAccComposeLocal'
)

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
    $runRegex = '^(' + ($TfMatrixSmoke -join '|') + ')$'
    $savedTf = $env:HARNESS_TF_VERSION
    try {
        foreach ($ver in $versions) {
            $started = Get-Date
            $console = Join-Path $outDir "$ver.console.log"
            $errLog = Join-Path $outDir "$ver.console.err.log"
            $goLog = Join-Path $outDir "$ver.go.log"
            Write-Build Cyan "TerraformMatrix: terraform $ver"
            $env:HARNESS_TF_VERSION = $ver
            # Hard limit per version: a stuck run fails its row (and its process tree is killed) instead of hanging the matrix.
            $proc = Start-Process -FilePath 'pwsh' -PassThru -NoNewWindow -RedirectStandardOutput $console -RedirectStandardError $errLog -ArgumentList @(
                '-NoProfile', '-File', (Join-Path $harness 'Invoke-E2E.ps1'), '-Run', $runRegex, '-Timeout', '12m', '-Log', $goLog)
            $timedOut = -not $proc.WaitForExit($limitMin * 60 * 1000)
            if ($timedOut) {
                & taskkill.exe /PID $proc.Id /T /F *> $null
                $proc.WaitForExit(30000) | Out-Null
                $exit = 124
            } else { $exit = $proc.ExitCode }
            $goText = if (Test-Path -LiteralPath $goLog) { @(Get-Content -LiteralPath $goLog) } else { @() }
            $passed = [System.Collections.Generic.List[string]]::new()
            $failed = [System.Collections.Generic.List[string]]::new()
            $tfSkips = [System.Collections.Generic.List[string]]::new()
            $otherSkips = [System.Collections.Generic.List[string]]::new()
            for ($i = 0; $i -lt $goText.Count; $i++) {
                $line = $goText[$i]
                if ($line -match '^--- PASS: (\S+)') { $passed.Add($Matches[1]) }
                elseif ($line -match '^--- FAIL: (\S+)') { $failed.Add($Matches[1]) }
                elseif ($line -match '^--- SKIP: (\S+)') {
                    $name = $Matches[1]
                    # The skip reason is the indented line(s) after the header (go test -v), or the line before it in the sub-test stream.
                    $reason = ''
                    for ($j = $i + 1; $j -lt [Math]::Min($i + 4, $goText.Count) -and $goText[$j] -match '^\s+'; $j++) { $reason += ' ' + $goText[$j].Trim() }
                    if (-not $reason) { for ($j = $i - 1; $j -ge [Math]::Max($i - 4, 0); $j--) { $reason = ' ' + $goText[$j].Trim() + $reason; if ($goText[$j] -match '^=== ') { break } } }
                    if ($reason -match '(?i)terraform.*(version|constraint|below|older|requires)|tfversion|>=\s*1\.\d+') {
                        $need = if ($reason -match '(\d+\.\d+(\.\d+)?)') { "needs >= $($Matches[1])" } else { 'needs a newer Terraform' }
                        $tfSkips.Add("$name ($need)")
                    } else { $otherSkips.Add("$name ($($reason.Trim()))") }
                }
            }
            $status = 'fail'
            if (-not $timedOut -and $exit -eq 0 -and $failed.Count -eq 0 -and $otherSkips.Count -eq 0) {
                if ($passed.Count -ge 1) { $status = 'pass' } elseif ($tfSkips.Count -ge 1) { $status = 'skip-only' }
            }
            $tfLine = ''
            $m = Select-String -LiteralPath $console -Pattern '^Terraform (\S+) at ' | Select-Object -First 1
            if ($m) { $tfLine = "Terraform $($m.Matches[0].Groups[1].Value) installed; " }
            $note = "${tfLine}passed $($passed.Count)/$($TfMatrixSmoke.Count)"
            if ($passed.Count) { $note += "; passed: $($passed -join ',')" }
            if ($tfSkips.Count) { $note += "; skipped: $($tfSkips -join ', ')" }
            if ($otherSkips.Count) { $note += "; skipped (not by tfversion): $($otherSkips -join ', ')" }
            if ($failed.Count) { $note += "; failed: $($failed -join ',')" }
            if ($timedOut) { $note += "; TIMED OUT after $limitMin min (hard limit per version), harness torn down" }
            if (-not $goText) { $note += '; no go test output (the harness did not come up, see ' + (Split-Path -Leaf $console) + ')' }
            elseif ($exit -ne 0 -and -not $failed.Count -and -not $timedOut) { $note += "; Invoke-E2E exit $exit with no failed test (see $(Split-Path -Leaf $goLog))" }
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
