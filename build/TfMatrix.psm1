# Result parsing and verdict of the TerraformMatrix task (build/tfmatrix.tasks.ps1). Pure functions over the text of a
# `go test -v` log, so build/tfmatrix.tests.ps1 can test them without the harness.

# What a skip reason from terraform-plugin-testing's tfversion checks looks like, e.g.
# "Terraform CLI version 1.9.8 is below minimum version 1.10.0: skipping test".
function Get-TfMatrixSkipNeed {
    param([string]$Reason)
    if ($Reason -match 'minimum version (\d+\.\d+(?:\.\d+)?)') { return "needs >= $($Matches[1])" }
    if ($Reason -match '>=\s*(\d+\.\d+(?:\.\d+)?)') { return "needs >= $($Matches[1])" }
    if ($Reason -match 'is below (\d+\.\d+(?:\.\d+)?)') { return "needs >= $($Matches[1])" }
    return 'needs a newer Terraform'
}

# Parses go test -v output. Returns Passed, Failed, TfSkips (display strings), TfSkipNames and OtherSkips.
function ConvertFrom-TfMatrixGoLog {
    param([string[]]$GoText = @())
    $passed = [System.Collections.Generic.List[string]]::new()
    $failed = [System.Collections.Generic.List[string]]::new()
    $tfSkips = [System.Collections.Generic.List[string]]::new()
    $tfSkipNames = [System.Collections.Generic.List[string]]::new()
    $otherSkips = [System.Collections.Generic.List[string]]::new()
    for ($i = 0; $i -lt $GoText.Count; $i++) {
        $line = $GoText[$i]
        if ($line -match '^--- PASS: (\S+)') { $passed.Add($Matches[1]) }
        elseif ($line -match '^--- FAIL: (\S+)') { $failed.Add($Matches[1]) }
        elseif ($line -match '^--- SKIP: (\S+)') {
            $name = $Matches[1]
            # The skip reason is the indented line(s) after the header (go test -v), or the line before it in the sub-test stream.
            $reason = ''
            for ($j = $i + 1; $j -lt [Math]::Min($i + 4, $GoText.Count) -and $GoText[$j] -match '^\s+'; $j++) { $reason += ' ' + $GoText[$j].Trim() }
            if (-not $reason) { for ($j = $i - 1; $j -ge [Math]::Max($i - 4, 0); $j--) { $reason = ' ' + $GoText[$j].Trim() + $reason; if ($GoText[$j] -match '^=== ') { break } } }
            if ($reason -match '(?i)terraform.*(version|constraint|below|older|requires)|tfversion|>=\s*1\.\d+') {
                $tfSkips.Add("$name ($(Get-TfMatrixSkipNeed $reason))")
                $tfSkipNames.Add($name)
            } else { $otherSkips.Add("$name ($($reason.Trim()))") }
        }
    }
    [pscustomobject]@{ Passed = $passed.ToArray(); Failed = $failed.ToArray(); TfSkips = $tfSkips.ToArray(); TfSkipNames = $tfSkipNames.ToArray(); OtherSkips = $otherSkips.ToArray() }
}

# Every test a version runs: the common smoke set, then its extras (Pass: must pass; SkipDetect: must be skipped by tfversion).
function Get-TfMatrixTestList {
    param([string]$Version, [string[]]$Smoke, [hashtable]$Extra)
    $e = $Extra[$Version]
    $pass = @(if ($e -and $e.Pass) { @($e.Pass) } else { @() })
    $skip = @(if ($e -and $e.SkipDetect) { @($e.SkipDetect) } else { @() })
    $swarm = @(if ($e -and $e.Swarm) { @($e.Swarm) } else { @() })
    # Plain: the tests of the plain harness pass. ExtraSwarm: run alone in a second, -SwarmInit pass; must PASS there.
    [pscustomobject]@{ Smoke = @($Smoke); ExtraPass = $pass; ExtraSkip = $skip; ExtraSwarm = $swarm
        Plain = @($Smoke) + $pass + $skip; All = @($Smoke) + $pass + $skip + $swarm }
}

# Status and note of one version. status=pass: exit 0, no timeout, no failed test, no non-tfversion skip, every smoke and
# extra test passed or (smoke only) was skipped by tfversion, every ExtraPass test PASSED (a skip of it fails), every
# SkipDetect test appears in the tfversion skips, and at least one test passed. ExtraSwarm tests run in the second
# (-SwarmInit) pass, whose parsed log is ParsedSwarm: each must PASS there (a skip, e.g. no swarm manager, fails), and
# that pass's failures, other skips, exit code and timeout count like the plain pass's.
function Get-TfMatrixVerdict {
    param([string]$Version, [string[]]$Smoke, [hashtable]$Extra, $Parsed, [int]$Exit, [bool]$TimedOut, [bool]$HaveOutput = $true,
        [string]$InstalledTf = '', [int]$LimitMin = 15, [string]$ConsoleName = '', [string]$GoLogName = '',
        $ParsedSwarm = $null, [int]$ExitSwarm = 0, [bool]$TimedOutSwarm = $false, [bool]$HaveOutputSwarm = $true)
    $list = Get-TfMatrixTestList -Version $Version -Smoke $Smoke -Extra $Extra
    $problems = [System.Collections.Generic.List[string]]::new()
    foreach ($t in $list.ExtraPass) { if ($Parsed.Passed -notcontains $t) { $problems.Add("extra test $t did not pass") } }
    if ($list.ExtraSwarm.Count) {
        if ($null -eq $ParsedSwarm) { $ParsedSwarm = ConvertFrom-TfMatrixGoLog -GoText @() }
        foreach ($t in $list.ExtraSwarm) { if ($ParsedSwarm.Passed -notcontains $t) { $problems.Add("swarm-pass test $t did not pass") } }
        if ($TimedOutSwarm) { $problems.Add("swarm pass timed out after $LimitMin min") }
        elseif ($ExitSwarm -ne 0) { $problems.Add("swarm pass exit $ExitSwarm") }
        if (-not $HaveOutputSwarm) { $problems.Add('swarm pass produced no go test output') }
        $sw = $ParsedSwarm
    } else { $sw = ConvertFrom-TfMatrixGoLog -GoText @() }
    $Parsed = [pscustomobject]@{ Passed = @($Parsed.Passed) + @($sw.Passed); Failed = @($Parsed.Failed) + @($sw.Failed)
        TfSkips = @($Parsed.TfSkips) + @($sw.TfSkips); TfSkipNames = @($Parsed.TfSkipNames) + @($sw.TfSkipNames); OtherSkips = @($Parsed.OtherSkips) + @($sw.OtherSkips) }
    foreach ($t in $list.ExtraSkip) { if ($Parsed.TfSkipNames -notcontains $t) { $problems.Add("skip detection: $t was not reported as skipped by tfversion") } }
    $status = 'fail'
    if (-not $TimedOut -and $Exit -eq 0 -and $Parsed.Failed.Count -eq 0 -and $Parsed.OtherSkips.Count -eq 0 -and $problems.Count -eq 0) {
        if ($Parsed.Passed.Count -ge 1) { $status = 'pass' } elseif ($Parsed.TfSkips.Count -ge 1) { $status = 'skip-only' }
    }
    $tfLine = if ($InstalledTf) { "Terraform $InstalledTf installed; " } else { '' }
    $note = "${tfLine}passed $($Parsed.Passed.Count)/$($list.All.Count)"
    if ($Parsed.Passed.Count) { $note += "; passed: $($Parsed.Passed -join ',')" }
    $features = @(@($list.ExtraPass) + @($list.ExtraSwarm) | Where-Object { $Parsed.Passed -contains $_ }) + @($list.ExtraSkip | Where-Object { $Parsed.TfSkipNames -contains $_ } | ForEach-Object { "$_ (skip detected)" })
    if ($features.Count) { $note += "; features: $($features -join ',')" }
    if ($Parsed.TfSkips.Count) { $note += "; skipped: $($Parsed.TfSkips -join ', ')" }
    if ($Parsed.OtherSkips.Count) { $note += "; skipped (not by tfversion): $($Parsed.OtherSkips -join ', ')" }
    if ($Parsed.Failed.Count) { $note += "; failed: $($Parsed.Failed -join ',')" }
    if ($problems.Count) { $note += "; missing: $($problems -join ', ')" }
    if ($TimedOut) { $note += "; TIMED OUT after $LimitMin min (hard limit per version), harness torn down" }
    if (-not $HaveOutput) { $note += "; no go test output (the harness did not come up, see $ConsoleName)" }
    elseif ($Exit -ne 0 -and -not $Parsed.Failed.Count -and -not $TimedOut) { $note += "; Invoke-E2E exit $Exit with no failed test (see $GoLogName)" }
    [pscustomobject]@{ Status = $status; Note = $note; Total = $list.All.Count }
}

Export-ModuleMember -Function Get-TfMatrixSkipNeed, ConvertFrom-TfMatrixGoLog, Get-TfMatrixTestList, Get-TfMatrixVerdict
