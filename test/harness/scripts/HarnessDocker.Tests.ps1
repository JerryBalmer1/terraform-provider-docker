#Requires -Modules @{ ModuleName = 'Pester'; ModuleVersion = '5.0.0' }
# Decision and wait loop of HarnessDocker.ps1 with every docker / process / sleep call mocked.
BeforeAll {
    . (Join-Path $PSScriptRoot 'HarnessDocker.ps1')
    $script:savedAuto = $env:HARNESS_DOCKER_AUTOSTART
    $script:savedTimeout = $env:HARNESS_DOCKER_START_TIMEOUT_SEC
    $script:savedHost = $env:DOCKER_HOST
}
AfterAll {
    $env:HARNESS_DOCKER_AUTOSTART = $script:savedAuto
    $env:HARNESS_DOCKER_START_TIMEOUT_SEC = $script:savedTimeout
    $env:DOCKER_HOST = $script:savedHost
}

Describe 'Get-DockerStartDecision' {
    It 'starts on Windows with a local daemon and Docker Desktop installed' {
        Get-DockerStartDecision -IsWindowsHost $true -DockerHost '' -AutoStart '' -DesktopPath 'C:\dd.exe' | Should -Be 'start'
    }
    It 'starts for a npipe DOCKER_HOST' {
        Get-DockerStartDecision -IsWindowsHost $true -DockerHost 'npipe:////./pipe/docker_engine' -AutoStart '' -DesktopPath 'C:\dd.exe' | Should -Be 'start'
    }
    It 'does not start for <h>' -ForEach @(@{ h = 'tcp://10.0.0.5:2375' }, @{ h = 'ssh://u@host' }) {
        Get-DockerStartDecision -IsWindowsHost $true -DockerHost $h -AutoStart '' -DesktopPath 'C:\dd.exe' | Should -Be 'remote'
    }
    It 'does not start off Windows' {
        Get-DockerStartDecision -IsWindowsHost $false -DockerHost '' -AutoStart '' -DesktopPath 'C:\dd.exe' | Should -Be 'not-windows'
    }
    It 'does not start when Docker Desktop is not installed' {
        Get-DockerStartDecision -IsWindowsHost $true -DockerHost '' -AutoStart '' -DesktopPath $null | Should -Be 'not-installed'
    }
    It 'does not start when HARNESS_DOCKER_AUTOSTART is <v>' -ForEach @(@{ v = '0' }, @{ v = 'false' }, @{ v = 'OFF' }, @{ v = 'no' }) {
        Get-DockerStartDecision -IsWindowsHost $true -DockerHost '' -AutoStart $v -DesktopPath 'C:\dd.exe' | Should -Be 'disabled'
    }
    It 'any other HARNESS_DOCKER_AUTOSTART value keeps auto-start on' {
        Get-DockerStartDecision -IsWindowsHost $true -DockerHost '' -AutoStart '1' -DesktopPath 'C:\dd.exe' | Should -Be 'start'
    }
}

Describe 'Ensure-HarnessDocker' {
    BeforeEach {
        $env:HARNESS_DOCKER_AUTOSTART = $null
        $env:HARNESS_DOCKER_START_TIMEOUT_SEC = $null
        $env:DOCKER_HOST = $null
        $script:infoCalls = 0
        Mock Start-HarnessSleep {}
        Mock Start-HarnessDockerDesktop {}
        Mock Write-Host {}
    }
    It 'does nothing when the daemon already answers' {
        Mock Invoke-HarnessDockerInfo { [pscustomobject]@{ ExitCode = 0; Output = '29.9.3' } }
        Mock Get-DockerStartDecision { throw 'must not decide' }
        $r = Ensure-HarnessDocker
        $r.Ok | Should -BeTrue
        $r.Started | Should -BeFalse
        Should -Invoke Start-HarnessDockerDesktop -Times 0
    }
    It 'starts Docker Desktop and returns once docker info succeeds' {
        Mock Get-DockerDesktopPath { 'C:\dd.exe' }
        Mock Get-DockerStartDecision { 'start' }
        Mock Invoke-HarnessDockerInfo {
            $script:infoCalls++
            if ($script:infoCalls -lt 4) { [pscustomobject]@{ ExitCode = 1; Output = 'down' } } else { [pscustomobject]@{ ExitCode = 0; Output = '29.9.3' } }
        }
        $r = Ensure-HarnessDocker
        $r.Ok | Should -BeTrue
        $r.Started | Should -BeTrue
        $r.WaitedSec | Should -Be 9
        Should -Invoke Start-HarnessDockerDesktop -Times 1 -Exactly -ParameterFilter { $Path -eq 'C:\dd.exe' }
        Should -Invoke Write-Host -Times 1 -Exactly
    }
    It 'fails with the waited time on timeout' {
        $env:HARNESS_DOCKER_START_TIMEOUT_SEC = '9'
        Mock Get-DockerDesktopPath { 'C:\dd.exe' }
        Mock Get-DockerStartDecision { 'start' }
        Mock Invoke-HarnessDockerInfo { [pscustomobject]@{ ExitCode = 1; Output = 'still down' } }
        $r = Ensure-HarnessDocker
        $r.Ok | Should -BeFalse
        $r.Started | Should -BeTrue
        $r.WaitedSec | Should -Be 9
        $r.Output | Should -Be 'still down'
        $r.Detail | Should -Match 'waited for 9 s'
        Should -Invoke Start-HarnessDockerDesktop -Times 1 -Exactly
    }
    It 'does not start anything when the decision is <d>' -ForEach @(@{ d = 'remote' }, @{ d = 'not-windows' }, @{ d = 'disabled' }, @{ d = 'not-installed' }) {
        Mock Get-DockerStartDecision { $d }.GetNewClosure()
        Mock Invoke-HarnessDockerInfo { [pscustomobject]@{ ExitCode = 1; Output = 'down' } }
        $r = Ensure-HarnessDocker
        $r.Ok | Should -BeFalse
        $r.Started | Should -BeFalse
        $r.Decision | Should -Be $d
        Should -Invoke Start-HarnessDockerDesktop -Times 0
        Should -Invoke Start-HarnessSleep -Times 0
    }
}
