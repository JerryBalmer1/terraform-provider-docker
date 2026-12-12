# Pure helpers of the LinuxClientMatrix task (build/linuxclientmatrix.tasks.ps1); no harness needed,
# tested by test/harness/linuxclient/LinuxClient.tests.ps1.

# Names to run: the smoke set, the $LinuxClientMatrixExtra array, LINUXCLIENTMATRIX_EXTRA (comma-separated) and the
# keys of the extra-setup table, de-duplicated, in that order.
function Get-LinuxClientTestNames {
    param([string[]]$Smoke, [string[]]$Extra = @(), [string]$EnvExtra = '', [string[]]$SetupNames = @())
    $envNames = @($EnvExtra -split ',' | ForEach-Object { $_.Trim() } | Where-Object { $_ })
    @(@($Smoke) + @($Extra) + $envNames + @($SetupNames)) | Where-Object { $_ } | Select-Object -Unique
}

# The header line and one line per test from the go test -v log (the text the container printed).
# The container prints "linuxclient: kernel=<uname -sr>" first.
function Get-LinuxClientResultLines {
    param(
        [string[]]$Names, [string[]]$GoText = @(), [string]$GoVersion = '', [string]$TerraformVersion = '', [string]$Image = '',
        [int]$Seconds = 0, [int]$Exit = 0, [bool]$TimedOut = $false, [int]$LimitMin = 15, [string]$GoLogName = 'linuxclient.go.log'
    )
    $kernel = ''
    foreach ($l in $GoText) { if ($l -match '^linuxclient: kernel=(.+?)\s*$') { $kernel = $Matches[1]; break } }
    $header = "linuxclient header go=$GoVersion terraform=$TerraformVersion kernel=$($kernel -replace ' ', '_') image=$Image seconds=$Seconds exit=$Exit"
    if ($TimedOut) { $header += " note=TIMED OUT after $LimitMin min (hard limit), process tree killed, harness torn down, container removed" }
    elseif (-not $GoText) { $header += ' note=no output (the harness or the Linux client container did not come up, see linuxclient.console.log)' }
    elseif (-not $kernel) { $header += ' note=the container never started the tests (see the go log)' }
    $lines = [System.Collections.Generic.List[string]]::new()
    $lines.Add($header)
    foreach ($t in $Names) {
        $res = $null; $secs = 0; $why = ''
        for ($i = 0; $i -lt $GoText.Count; $i++) {
            if ($GoText[$i] -match "^--- (PASS|FAIL|SKIP): $([regex]::Escape($t)) \(([0-9.]+)s\)") {
                $res = $Matches[1]; $secs = [int][math]::Round([double]$Matches[2])
                if ($res -eq 'SKIP') { for ($j = $i + 1; $j -lt [Math]::Min($i + 4, $GoText.Count) -and $GoText[$j] -match '^\s+'; $j++) { $why += ' ' + $GoText[$j].Trim() } }
                break
            }
        }
        $note = ''
        switch ($res) {
            'PASS' { $status = 'pass' }
            'SKIP' { $status = 'not-applicable'; $note = "skipped:$($why.TrimEnd())" }
            'FAIL' { $status = 'fail'; $note = "see $GoLogName" }
            default { $status = 'fail'; $note = $(if ($TimedOut) { 'no result: run timed out' } else { "no result in the go log (see $GoLogName)" }) }
        }
        $lines.Add("linuxclient test=$t status=$status seconds=$secs note=$note")
    }
    , $lines.ToArray()
}
Export-ModuleMember -Function Get-LinuxClientTestNames, Get-LinuxClientResultLines
