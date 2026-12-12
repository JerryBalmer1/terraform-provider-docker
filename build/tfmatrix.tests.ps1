# Pester tests of the TerraformMatrix result parsing (build/TfMatrix.psm1); no harness needed.
# Run: pwsh -NoProfile -Command "Invoke-Pester build/tfmatrix.tests.ps1"

BeforeAll {
    Import-Module (Join-Path $PSScriptRoot 'TfMatrix.psm1') -Force
    $script:Smoke = @('TestAccConnectVerify_minAPIVersionFloor', 'TestAccConnectVerify_apiVersionPin',
        'TestAccContainer_basic', 'TestAccNetwork_basic', 'TestAccVolume_basic', 'TestAccImagePull', 'TestAccComposeLocal')
    $script:Extra = @{
        '1.9.8'  = @{ Pass = @('TestAccTfFloor_ephemeralRejectedOnOldTerraform'); SkipDetect = @('TestAccTfFloor_skippedByTfversion') }
        '1.10.5' = @{ Pass = @('TestAccTfFloor_ephemeral') }
        '1.11.4' = @{ Pass = @('TestAccTfFloor_ephemeral'); Swarm = @('TestAccTfFloor_writeOnly') }
        '1.13.5' = @{ Pass = @('TestAccTfFloor_ephemeral'); Swarm = @('TestAccTfFloor_writeOnly') }
    }
    function script:PassLog([string[]]$Names) { $Names | ForEach-Object { "=== RUN   $_"; "--- PASS: $_ (1.20s)" }; 'PASS' }
    function script:Verdict($Ver, $Log, $Exit = 0, $Timed = $false, $SwarmLog = $null, $SwarmExit = 0, $SwarmTimed = $false) {
        $parsed = ConvertFrom-TfMatrixGoLog -GoText $Log
        $extra = @{}
        if ($null -ne $SwarmLog) {
            $extra = @{ ParsedSwarm = (ConvertFrom-TfMatrixGoLog -GoText $SwarmLog); ExitSwarm = $SwarmExit; TimedOutSwarm = $SwarmTimed; HaveOutputSwarm = [bool]$SwarmLog }
        }
        Get-TfMatrixVerdict -Version $Ver -Smoke $script:Smoke -Extra $script:Extra -Parsed $parsed -Exit $Exit -TimedOut $Timed -HaveOutput ([bool]$Log) @extra
    }
    $script:WO = 'TestAccTfFloor_writeOnly'
    $script:SkipLog = @(
        '=== RUN   TestAccTfFloor_skippedByTfversion',
        '    tfmatrix_floor_acc_test.go:99: Terraform CLI version 1.9.8 is below minimum version 1.10.0: skipping test',
        '--- SKIP: TestAccTfFloor_skippedByTfversion (0.31s)')
    $script:SkipLogGoV = @(
        '=== RUN   TestAccTfFloor_skippedByTfversion',
        '--- SKIP: TestAccTfFloor_skippedByTfversion (0.31s)',
        '    tfmatrix_floor_acc_test.go:99: Terraform CLI version 1.9.8 is below minimum version 1.10.0: skipping test')
}

Describe 'ConvertFrom-TfMatrixGoLog' {
    It 'reads the real tfversion SkipBelow reason and names the floor, not the CLI version' {
        $p = ConvertFrom-TfMatrixGoLog -GoText $script:SkipLogGoV
        $p.TfSkipNames | Should -Be @('TestAccTfFloor_skippedByTfversion')
        $p.TfSkips | Should -Be @('TestAccTfFloor_skippedByTfversion (needs >= 1.10.0)')
        $p.OtherSkips.Count | Should -Be 0
    }
    It 'reads a reason printed before the header' {
        (ConvertFrom-TfMatrixGoLog -GoText $script:SkipLog).TfSkipNames | Should -Be @('TestAccTfFloor_skippedByTfversion')
    }
    It 'classifies a TF_ACC skip as not by tfversion' {
        $p = ConvertFrom-TfMatrixGoLog -GoText @('--- SKIP: TestAccNetwork_basic (0.00s)', '    x_test.go:3: TF_ACC_AUTH_REGISTRY not set; skipping')
        $p.TfSkipNames.Count | Should -Be 0
        $p.OtherSkips.Count | Should -Be 1
    }
    It 'collects passes and fails' {
        $p = ConvertFrom-TfMatrixGoLog -GoText @('--- PASS: A (1s)', '--- FAIL: B (2s)', '    --- PASS: B/sub (1s)')
        $p.Passed | Should -Be @('A')
        $p.Failed | Should -Be @('B')
    }
}

Describe 'Get-TfMatrixVerdict' {
    It 'passes 1.13.5 with smoke and extras and lists the features' {
        $v = Verdict '1.13.5' (PassLog ($script:Smoke + $script:Extra['1.13.5'].Pass)) 0 $false (PassLog @($script:WO))
        $v.Status | Should -Be 'pass'
        $v.Note | Should -Match 'passed 9/9'
        $v.Note | Should -Match 'features: TestAccTfFloor_ephemeral,TestAccTfFloor_writeOnly'
    }
    It 'passes 1.10.5 with one extra' {
        $v = Verdict '1.10.5' (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral'))
        $v.Status | Should -Be 'pass'
        $v.Note | Should -Match 'passed 8/8'
    }
    It 'passes 1.9.8 only when the skip-detection test is skipped by tfversion' {
        $log = (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeralRejectedOnOldTerraform')) + $script:SkipLogGoV
        $v = Verdict '1.9.8' $log
        $v.Status | Should -Be 'pass'
        $v.Note | Should -Match 'passed 8/9'
        $v.Note | Should -Match 'skipped: TestAccTfFloor_skippedByTfversion \(needs >= 1\.10\.0\)'
        $v.Note | Should -Match 'features: TestAccTfFloor_ephemeralRejectedOnOldTerraform,TestAccTfFloor_skippedByTfversion \(skip detected\)'
    }
    It 'fails 1.9.8 when the skip-detection test passed instead of skipping' {
        $v = Verdict '1.9.8' (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeralRejectedOnOldTerraform' + 'TestAccTfFloor_skippedByTfversion'))
        $v.Status | Should -Be 'fail'
        $v.Note | Should -Match 'skip detection: TestAccTfFloor_skippedByTfversion'
    }
    It 'keeps the swarm test out of the plain run list and runs it alone in the swarm pass' {
        $l = Get-TfMatrixTestList -Version '1.11.4' -Smoke $script:Smoke -Extra $script:Extra
        $l.Plain | Should -Not -Contain $script:WO
        $l.ExtraSwarm | Should -Be @($script:WO)
        $l.All | Should -Contain $script:WO
        (Get-TfMatrixTestList -Version '1.10.5' -Smoke $script:Smoke -Extra $script:Extra).ExtraSwarm.Count | Should -Be 0
    }
    It 'fails 1.11.4 when the swarm pass never ran' {
        $v = Verdict '1.11.4' (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral'))
        $v.Status | Should -Be 'fail'
        $v.Note | Should -Match 'swarm-pass test TestAccTfFloor_writeOnly did not pass'
    }
    It 'fails 1.11.4 when the swarm test is skipped (tfversion or no swarm manager)' {
        $plain = PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral')
        $sw = @('--- SKIP: TestAccTfFloor_writeOnly (0.1s)', '    x.go:1: Terraform CLI version 1.11.4 is below minimum version 1.12.0: skipping test')
        $v = Verdict '1.11.4' $plain 0 $false $sw
        $v.Status | Should -Be 'fail'
        $v.Note | Should -Match 'writeOnly did not pass'
        $sw2 = @('--- SKIP: TestAccTfFloor_writeOnly (0.0s)', '    x.go:1: DOCKER_HOST is not a swarm manager; skipping')
        $v2 = Verdict '1.11.4' $plain 0 $false $sw2
        $v2.Status | Should -Be 'fail'
        $v2.Note | Should -Match 'skipped \(not by tfversion\): TestAccTfFloor_writeOnly'
    }
    It 'passes 1.11.4 with the swarm test passing in its own pass and counts it in the total' {
        $v = Verdict '1.11.4' (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral')) 0 $false (PassLog @($script:WO))
        $v.Status | Should -Be 'pass'
        $v.Note | Should -Match 'passed 9/9'
    }
    It 'fails 1.11.4 when the swarm pass fails, exits non-zero or times out' {
        $plain = PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral')
        (Verdict '1.11.4' $plain 0 $false ((PassLog @($script:WO)) + '--- FAIL: TestAccTfFloor_other (1s)')).Status | Should -Be 'fail'
        (Verdict '1.11.4' $plain 0 $false (PassLog @($script:WO)) 1).Note | Should -Match 'swarm pass exit 1'
        (Verdict '1.11.4' $plain 0 $false (PassLog @($script:WO)) 124 $true).Note | Should -Match 'swarm pass timed out'
    }
    It 'fails on a non-tfversion skip' {
        $log = (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral')) + @('--- SKIP: TestAccImagePull (0s)', '    x.go:1: TF_ACC_REGISTRY_NODES not set; skipping')
        $v = Verdict '1.10.5' $log
        $v.Status | Should -Be 'fail'
        $v.Note | Should -Match 'skipped \(not by tfversion\): TestAccImagePull'
    }
    It 'fails on a failed test, a timeout, a non-zero exit and no output' {
        (Verdict '1.10.5' ((PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral')) + '--- FAIL: TestAccVolume_basic (1s)')).Status | Should -Be 'fail'
        (Verdict '1.10.5' (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral')) 124 $true).Note | Should -Match 'TIMED OUT after 15 min'
        (Verdict '1.10.5' (PassLog ($script:Smoke + 'TestAccTfFloor_ephemeral')) 1).Status | Should -Be 'fail'
        $none = Verdict '1.10.5' @()
        $none.Status | Should -Be 'fail'
        $none.Note | Should -Match 'no go test output'
    }
    It 'keeps the result line format parseable' {
        $v = Verdict '1.13.5' (PassLog ($script:Smoke + $script:Extra['1.13.5'].Pass)) 0 $false (PassLog @($script:WO))
        "terraform=1.13.5 status=$($v.Status) seconds=5 note=$($v.Note)" | Should -Match '^terraform=(\S+) status=(pass|fail|skip-only) seconds=\d+ note=.+'
    }
}
