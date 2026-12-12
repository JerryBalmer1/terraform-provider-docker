# SELinuxMatrix: the provider against a Docker Engine on an SELinux-enforcing Rocky Linux 9 VM (KVM, inside the WSL
# Ubuntu distro, reached over ssh://rocky@127.0.0.1:<port>). Dot-sourced by terraform-provider-docker.build.ps1.
# MANUAL / OPT-IN: not part of the default task, PreRelease or CI (it needs WSL with /dev/kvm, a 650 MB image download,
# the network and up to 45 minutes). Nothing else may depend on it.
#
# Flow (test/harness/selinux/):
#   1. harness-down (the dind harness is stopped first, for memory: WSL is capped at 4 GB shared; nothing is restored).
#   2. vm-up.ps1: installs qemu and cloud-image tools in WSL when missing, downloads the Rocky image pinned below
#      (SHA-256 checked; the cache is /var/lib/tpd-selinux/cache inside WSL), boots a throw-away overlay with KVM, 2 GB
#      RAM, 2 vCPUs and a cloud-init seed that installs Docker Engine from Docker's CentOS repo, keeps SELinux enforcing
#      ("selinux-enabled": true in daemon.json) and authorises a key pair generated for this run.
#   3. vm-wait.sh: waits for `getenforce` = Enforcing and `docker info` over SSH, prepares /srv/tfacc-selinux on the VM.
#   4. The smoke set plus the TestAccSELinux_* tests run as a compiled test binary on this machine with DOCKER_HOST
#      ssh://rocky@127.0.0.1:<port>. The provider's SSH transport is pure Go and takes the key from <USERPROFILE>/.ssh
#      and the host key from its known_hosts, so the test process gets a USERPROFILE/HOME of its own (run/home) holding
#      only this run's key and known_hosts. Test-only convention: TF_ACC_SELINUX=1, TF_ACC_SELINUX_DIR=<dir on the VM>.
#   5. Always (finally): vm-down.ps1 stops qemu, deletes the overlay disk, seed and key, and checks no qemu is left.
#
# TPD_SELINUX_HOSTKEYS=ed25519 makes the VM an ed25519-only SSH server (sshd offers and known_hosts lists only those types).
#
# Results: test/harness/.logs/selinuxmatrix/results.txt, a header line
#   selinux header enforce=<getenforce> docker=<server version> rocky=<VERSION_ID> secopts=... seconds=N exit=N [note=...]
# then one line per test:
#   selinux test=<name> status=pass|fail|not-applicable seconds=N note=...
# not-applicable: a smoke test that needs a harness service (registry, Swarm, ...) and so skips or cannot run here.
# A failing test never fails the task: the result lines are the product. The task fails only when the VM could not be
# torn down (a qemu left running).

# Pinned in reference/SOURCES.md (PinCheck).
$RockyImageName = 'Rocky-9-GenericCloud-Base-9.9-20261112.0.x86_64.qcow2'
$RockyImageSha256 = '4f88f4209de50813d8054ab97309e7169a580206a0c4ea04f375d36c4846d50e'

# The common smoke set (as EngineMatrix and PodmanMatrix), then the SELinux tests.
$SELinuxMatrixSmoke = @(
    'TestAccConnectVerify_minAPIVersionFloor', 'TestAccConnectVerify_apiVersionPin',
    'TestAccContainer_basic', 'TestAccNetwork_basic', 'TestAccVolume_basic', 'TestAccImagePull', 'TestAccComposeLocal'
)
$SELinuxMatrixTests = @(
    'TestAccSELinux_bindWithoutRelabelDenied', 'TestAccSELinux_bindRelabelZ', 'TestAccSELinux_bindRelabelzShared'
)
# Not run: test name -> why it does not apply to a plain single VM without the dind harness.
$SELinuxMatrixNotApplicable = [ordered]@{
    'TestAccSwarmInit_basic' = 'needs a Swarm manager (the harness -SwarmInit pass); the VM is a standalone engine'
}

# Synopsis: Manual, opt-in: Docker on an SELinux-enforcing Rocky Linux 9 KVM VM in WSL; smoke set plus TestAccSELinux_* over ssh; one result line per test under test/harness/.logs/selinuxmatrix.
task SELinuxMatrix {
    requires -Variable GoExe
    $harness = Join-Path $BuildRoot 'test/harness'
    $selinux = Join-Path $harness 'selinux'
    $outDir = Join-Path $harness '.logs/selinuxmatrix'
    $runDir = Join-Path $outDir 'run'
    $null = New-Item -ItemType Directory -Force $outDir
    $results = Join-Path $outDir 'results.txt'
    $vmLog = Join-Path $outDir 'vm.log'
    $goLog = Join-Path $outDir 'selinux.go.log'
    $errLog = Join-Path $outDir 'selinux.go.err.log'
    foreach ($f in $results, $vmLog, $goLog, $errLog) { Remove-Item -LiteralPath $f -Force -ErrorAction Ignore }
    if (Test-Path -LiteralPath $runDir) { Remove-Item -LiteralPath $runDir -Recurse -Force -ErrorAction Ignore }
    $null = New-Item -ItemType Directory -Force $runDir

    # Hard time limit for the whole task, minutes (SELINUXMATRIX_LIMIT_MIN overrides; never above 45).
    $limitMin = if ($env:SELINUXMATRIX_LIMIT_MIN) { [math]::Min(45, [int]$env:SELINUXMATRIX_LIMIT_MIN) } else { 45 }
    $started = Get-Date
    $deadline = $started.AddMinutes($limitMin)
    $port = 12522
    $hostDir = '/srv/tfacc-selinux'
    $all = @($SELinuxMatrixSmoke) + @($SELinuxMatrixTests)
    $info = $null; $note = ''; $exit = 1; $ran = $false; $timedOut = $false; $downFailed = $false
    $saved = @{}
    try {
        # 1. Free the memory of the dind harness; nothing is restored afterwards.
        Write-Build Cyan 'SELinuxMatrix: harness-down'
        & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null

        # 2-3. Boot and wait (vm-up.ps1 runs vm-up.sh and vm-wait.sh).
        $remainSec = [int]($deadline - (Get-Date)).TotalSeconds
        Write-Build Cyan "SELinuxMatrix: booting $RockyImageName (KVM, 2 GB, 2 vCPUs), limit $limitMin min in all"
        $waitSec = [math]::Max(60, [math]::Min(1200, $remainSec - 900))
        & pwsh -NoProfile -File (Join-Path $selinux 'vm-up.ps1') -RunDir $runDir -ImageName $RockyImageName -ImageSha256 $RockyImageSha256 -Port $port -ReadyTimeoutSec $waitSec -HostDir $hostDir -HostKeyTypes $(if ($env:TPD_SELINUX_HOSTKEYS) { $env:TPD_SELINUX_HOSTKEYS } else { 'ecdsa,ed25519,rsa' }) *>&1 | Tee-Object -FilePath $vmLog | ForEach-Object { Write-Host $_ }
        $vmJson = Join-Path $runDir 'vm.json'
        if (-not (Test-Path -LiteralPath $vmJson)) {
            $note = "the VM did not come up (see $(Split-Path -Leaf $vmLog))"
        } else {
            $info = Get-Content -LiteralPath $vmJson -Raw | ConvertFrom-Json

            # 4. Compile the tests, then run the binary against the VM.
            $bin = Join-Path $runDir $(if ($IsWindows) { 'selinux.test.exe' } else { 'selinux.test' })
            Push-Location $BuildRoot
            try { & $GoExe test -c -o $bin ./internal/provider *>> $goLog; $built = ($LASTEXITCODE -eq 0) } finally { Pop-Location }
            if (-not $built) { $note = 'go test -c failed (see selinux.go.log)' } else {
                $exe = if ($IsWindows) { 'terraform.exe' } else { 'terraform' }
                $tf = Get-ChildItem -Path (Join-Path $harness '.bin') -Directory -Filter 'terraform_*' -ErrorAction Ignore |
                    Sort-Object { try { [version]($_.Name -replace '^terraform_', '') } catch { [version]'0.0' } } -Descending |
                    ForEach-Object { Join-Path $_.FullName $exe } | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
                $homeDir = Join-Path $runDir 'home'
                $vars = [ordered]@{
                    TF_ACC = '1'; TF_ACC_SELINUX = '1'; TF_ACC_SELINUX_DIR = $hostDir
                    DOCKER_HOST = "ssh://$($info.user)@127.0.0.1:$($info.port)"
                    HOME = $homeDir; USERPROFILE = $homeDir
                    DOCKER_CONTEXT = ''; DOCKER_TLS_VERIFY = ''; DOCKER_CERT_PATH = ''
                }
                if ($tf) { $vars['TF_ACC_TERRAFORM_PATH'] = $tf }
                foreach ($k in $vars.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k); [Environment]::SetEnvironmentVariable($k, $vars[$k]) }
                $runRegex = '^(' + ($all -join '|') + ')$'
                $remainMin = [math]::Max(5, [int][math]::Floor(($deadline - (Get-Date)).TotalMinutes))
                Write-Build Cyan "SELinuxMatrix: $($all.Count) tests against $($vars.DOCKER_HOST), limit $remainMin min"
                $proc = Start-Process -FilePath $bin -PassThru -NoNewWindow -WorkingDirectory (Join-Path $BuildRoot 'internal/provider') `
                    -RedirectStandardOutput $goLog -RedirectStandardError $errLog `
                    -ArgumentList @('-test.run', $runRegex, '-test.v', '-test.timeout', "$($remainMin)m", '-test.count', '1')
                $ran = $true
                $timedOut = -not $proc.WaitForExit($remainMin * 60 * 1000)
                if ($timedOut) {
                    if ($IsWindows) { & taskkill.exe /PID $proc.Id /T /F *> $null } else { Stop-Process -Id $proc.Id -Force -ErrorAction Ignore }
                    $proc.WaitForExit(30000) | Out-Null
                    $exit = 124
                } else { $exit = $proc.ExitCode }
            }
        }
    } finally {
        foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
        # 5. Always: stop the VM, delete the overlay disk, leave no qemu process.
        & pwsh -NoProfile -File (Join-Path $selinux 'vm-down.ps1') *>&1 | Tee-Object -FilePath $vmLog -Append | ForEach-Object { Write-Host $_ }
        if ($LASTEXITCODE -ne 0) { $downFailed = $true }
        if (Test-Path -LiteralPath $runDir) { Remove-Item -LiteralPath $runDir -Recurse -Force -ErrorAction Ignore }
    }

    $totalSecs = [int]((Get-Date) - $started).TotalSeconds
    $goText = if (Test-Path -LiteralPath $goLog) { Get-Content -LiteralPath $goLog } else { @() }
    $lines = [System.Collections.Generic.List[string]]::new()
    $header = if ($info) {
        "selinux header enforce=$($info.enforce) docker=$($info.docker) rocky=$($info.rocky) secopts=$($info.secopts) seconds=$totalSecs exit=$exit"
    } else { "selinux header enforce= docker= rocky= seconds=$totalSecs exit=$exit" }
    if ($note) { $header += " note=$note" }
    if ($timedOut) { $header += " note=TIMED OUT after $limitMin min (hard limit), process tree killed, VM shut down" }
    if ($downFailed) { $header += ' note=VM TEARDOWN FAILED: a qemu process may still be running in WSL (run test/harness/selinux/vm-down.ps1)' }
    $lines.Add($header)
    foreach ($t in $all) {
        $res = $null; $secs = 0
        foreach ($l in $goText) { if ($l -match "^--- (PASS|FAIL|SKIP): $t \(([0-9.]+)s\)") { $res = $Matches[1]; $secs = [int][math]::Round([double]$Matches[2]); break } }
        $n = ''
        switch ($res) {
            'PASS' { $status = 'pass' }
            'SKIP' {
                $why = ''
                for ($i = 0; $i -lt $goText.Count; $i++) { if ($goText[$i] -match "^--- SKIP: $t ") { if ($i + 1 -lt $goText.Count) { $why = $goText[$i + 1].Trim() }; break } }
                if ($t -like 'TestAccSELinux_*') { $status = 'fail'; $n = "skipped (verified nothing): $why" }
                else { $status = 'not-applicable'; $n = "skipped, needs a harness service or setting this VM lacks: $why" }
            }
            'FAIL' { $status = 'fail'; $n = "see $(Split-Path -Leaf $goLog)" }
            default { $status = 'fail'; $n = $(if ($timedOut) { 'no result: run timed out' } elseif (-not $ran) { 'not run: ' + $(if ($note) { $note } else { 'no VM' }) } else { "no result in the go log (see $(Split-Path -Leaf $goLog))" }) }
        }
        $lines.Add("selinux test=$t status=$status seconds=$secs note=$n")
    }
    foreach ($t in $SELinuxMatrixNotApplicable.Keys) { $lines.Add("selinux test=$t status=not-applicable seconds=0 note=$($SELinuxMatrixNotApplicable[$t])") }
    Set-Content -LiteralPath $results -Value $lines -Encoding utf8
    Write-Build White "SELinuxMatrix results: $results"
    foreach ($l in $lines) { Write-Build ($(if ($l -match 'status=fail') { 'Red' } else { 'Green' })) $l }
    if ($downFailed) { throw 'SELinuxMatrix: the VM could not be torn down; a qemu process may be left running in WSL.' }
    # A failing test does not fail the task: the result lines are the product.
}
