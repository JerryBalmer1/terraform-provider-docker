BeforeAll {
    $script:Script = Join-Path $PSScriptRoot 'Get-ReleaseNotes.ps1'
    $script:Dir = Join-Path ([System.IO.Path]::GetTempPath()) ("relnotes-" + [guid]::NewGuid())
    New-Item -ItemType Directory $script:Dir | Out-Null

    function script:Invoke-Notes([string]$Content, [string]$Version) {
        $cl = Join-Path $script:Dir 'CHANGELOG.md'
        $out = Join-Path $script:Dir 'notes.md'
        Remove-Item $out -ErrorAction Ignore
        [System.IO.File]::WriteAllText($cl, $Content)
        $msg = & pwsh -NoProfile -File $script:Script -Version $Version -Changelog $cl -Out $out
        [pscustomobject]@{
            Exit = $LASTEXITCODE
            Msg  = ($msg -join "`n")
            Text = if (Test-Path $out) { [System.IO.File]::ReadAllText($out) } else { $null }
        }
    }
    $script:Log = "# Changelog`n`n## [Unreleased]`n`n- next`n`n## [0.2.0] (2026-01-02)`n`n- two`n- two b`n`n## [0.2.0-rc1] (2026-01-01)`n`n- rc`n`n## [0.1.0] (2025-12-01)`n`n- one`n"
}
AfterAll { Remove-Item -Recurse -Force $script:Dir -ErrorAction Ignore }

Describe 'Get-ReleaseNotes' {
    It 'extracts a middle section, exclusive of the next heading' {
        $r = Invoke-Notes $script:Log '0.2.0'
        $r.Exit | Should -Be 0
        $r.Text | Should -Match '- two b'
        $r.Text | Should -Not -Match 'rc'
        $r.Text | Should -Not -Match '##'
    }
    It 'extracts the last section' {
        $r = Invoke-Notes $script:Log '0.1.0'
        $r.Exit | Should -Be 0
        $r.Text.Trim() | Should -Be '- one'
    }
    It 'does not confuse 0.2.0 with 0.2.0-rc1' {
        $r = Invoke-Notes $script:Log '0.2.0-rc1'
        $r.Text.Trim() | Should -Be '- rc'
    }
    It 'strips a leading v' {
        (Invoke-Notes $script:Log 'v0.1.0').Exit | Should -Be 0
    }
    It 'fails on an empty section' {
        $r = Invoke-Notes "## [0.3.0] (x)`n`n   `n## [0.2.0] (y)`n- a`n" '0.3.0'
        $r.Exit | Should -Be 1
        $r.Msg | Should -Match '::error::'
    }
    It 'fails on a missing section' {
        $r = Invoke-Notes $script:Log '9.9.9'
        $r.Exit | Should -Be 1
        $r.Msg | Should -Match '::error::'
    }
    It 'handles CRLF' {
        $r = Invoke-Notes ($script:Log -replace "`n", "`r`n") '0.2.0'
        $r.Exit | Should -Be 0
        $r.Text | Should -Not -Match "`r"
        $r.Text | Should -Match '- two b'
    }
}
