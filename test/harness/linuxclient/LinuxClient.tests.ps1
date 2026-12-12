# Pester tests of the LinuxClientMatrix result parsing; no harness needed.
# Run: pwsh -NoProfile -Command "Invoke-Pester test/harness/linuxclient/LinuxClient.tests.ps1"
BeforeAll { Import-Module (Join-Path $PSScriptRoot 'LinuxClient.psm1') -Force }
Describe 'Get-LinuxClientTestNames' {
    It 'merges smoke, array, env and setup names without duplicates' {
        $n = Get-LinuxClientTestNames -Smoke 'A', 'B' -Extra 'C', 'A' -EnvExtra ' D , B' -SetupNames 'E'
        ($n -join ',') | Should -Be 'A,B,C,D,E'
    }
    It 'handles empty extras' { (Get-LinuxClientTestNames -Smoke 'A') | Should -Be 'A' }
}
Describe 'Get-LinuxClientResultLines' {
    It 'classifies pass, fail, skip and missing' {
        $go = @('linuxclient: kernel=Linux 6.6.87-microsoft', '=== RUN   TestA', '--- PASS: TestA (1.4s)', '--- FAIL: TestB (2.0s)',
            '--- SKIP: TestC (0.00s)', '    x_test.go:1: needs thing')
        $l = Get-LinuxClientResultLines -Names 'TestA', 'TestB', 'TestC', 'TestD' -GoText $go -GoVersion go1.27.5 -TerraformVersion 1.14.9 -Image docker:29.9.3-dind -Seconds 9 -Exit 1
        $l[0] | Should -Be 'linuxclient header go=go1.27.5 terraform=1.14.9 kernel=Linux_6.6.87-microsoft image=docker:29.9.3-dind seconds=9 exit=1'
        $l[1] | Should -Be 'linuxclient test=TestA status=pass seconds=1 note='
        $l[2] | Should -Match 'status=fail'
        $l[3] | Should -Match 'status=not-applicable .*needs thing'
        $l[4] | Should -Match 'status=fail .*no result'
    }
    It 'notes a timeout and missing output' {
        (Get-LinuxClientResultLines -Names 'T' -GoText @() -TimedOut $true -Exit 124)[0] | Should -Match 'TIMED OUT'
        (Get-LinuxClientResultLines -Names 'T' -GoText @())[0] | Should -Match 'no output'
    }
}
