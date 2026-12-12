# LinuxClientMatrix: the provider's smoke set run from INSIDE a Linux container attached to the dind harness network, so
# the client side (provider binary, Terraform CLI, HOME, USER, unix paths) is Linux end to end while the daemon under test
# is the harness manager (DOCKER_HOST=tcp://manager:2375, registry manager:12380). Dot-sourced by
# terraform-provider-docker.build.ps1. Not part of the default task, PreRelease or CI (it needs the harness, the network
# and Docker); cap 45 minutes (Invoke-Logged -CapMinutes 45), hard limit LINUXCLIENTMATRIX_LIMIT_MIN (default 15).
#
# How: Invoke-E2E.ps1 -Script test/harness/linuxclient/Invoke-LinuxClient.ps1 (harness lifecycle, plain pass, no swarm
# init). The script builds `go test -c` for linux/amd64 (CGO_ENABLED=0), caches the Linux Terraform of the harness version
# (HARNESS_TF_VERSION / harness-up default, SHA256-checked) under test/harness/.bin/linux (git-ignored), and `docker run`s
# the base image the harness already pins (HARNESS_DIND_IMAGE, the dind image: no new pin) with the repo, binary and
# Terraform mounted read-only. The container is removed in a finally in the script and again here; the harness is always
# brought down. A failing test never fails the task: the result lines are the product.
#
# Results: test/harness/.logs/linuxclientmatrix/results.txt, a header line
#   linuxclient header go=<v> terraform=<v> kernel=<uname -sr, spaces as _> image=<base> seconds=N exit=N [note=...]
# then one line per test:
#   linuxclient test=<name> status=pass|fail|not-applicable seconds=N note=...
# (not-applicable: the test skipped itself; the note carries its reason.)
#
# EXTENSIBLE HOOK (the orchestrator adds tests without editing the task):
#   1. Plain names: append to $LinuxClientMatrixExtra below, or set LINUXCLIENTMATRIX_EXTRA=TestAccA,TestAccB.
#   2. A test with its own setup: add a row to $LinuxClientMatrixSetup, name -> hashtable with any of
#        Env        = @{ NAME = 'value' }                 extra container environment (container-side addresses!)
#        DockerArgs = @('-v', 'C:/x:/x:ro', '--cap-add', 'NET_ADMIN')   extra `docker run` arguments
#        Pre        = 'C:/path/pre.ps1'                   host script run (harness up, harness env loaded) before the
#                                                         container starts; each stdout line NAME=value becomes a container env var
#      The key is also run as a test. Rows are merged into one container run (one env, one argument list), so keep names unique.
#      From the command line: LINUXCLIENTMATRIX_SETUP='{"TestAccX":{"Env":{"A":"b"},"DockerArgs":["-v","a:b"]}}' (JSON, same shape).
#   Defaults inside the container: TF_ACC=1, TF_ACC_LINUX_CLIENT=1, DOCKER_HOST=tcp://manager:2375, TF_ACC_REGISTRY and
#   TF_ACC_REGISTRY_NODES=manager:12380, TF_ACC_TERRAFORM_PATH, TF_ACC_TERRAFORM_VERSION, HOME=/root, USER=root, and the
#   harness's TF_ACC_SEEDED_IMAGES / TF_ACC_SKIP_INTERNET / TPD_ACC_INTERNET. Nothing else of .env is passed (it holds
#   host 127.0.0.1 ports and Windows paths).

# Same smoke set as EngineMatrix / PodmanMatrix.
$LinuxClientMatrixSmoke = @(
    'TestAccConnectVerify_minAPIVersionFloor', 'TestAccConnectVerify_apiVersionPin',
    'TestAccContainer_basic', 'TestAccNetwork_basic', 'TestAccVolume_basic', 'TestAccImagePull', 'TestAccComposeLocal'
)
# Extra test names (hook 1).
$LinuxClientMatrixExtra = @('TestAccConnectLinuxClient_socketDetectionRootless', 'TestAccConnectLinuxClient_sshConfigAlias')
# Extra tests with their own setup (hook 2).
$LinuxClientMatrixSetup = @{}

Import-Module (Join-Path $BuildRoot 'test/harness/linuxclient/LinuxClient.psm1') -Force

# Synopsis: The smoke set (plus extras) run from a Linux container on the harness network; result lines under test/harness/.logs/linuxclientmatrix.
task LinuxClientMatrix {
    $harness = Join-Path $BuildRoot 'test/harness'
    $outDir = Join-Path $harness '.logs/linuxclientmatrix'
    $null = New-Item -ItemType Directory -Force $outDir
    $results = Join-Path $outDir 'results.txt'
    $console = Join-Path $outDir 'linuxclient.console.log'
    $errLog = Join-Path $outDir 'linuxclient.console.err.log'
    $goLog = Join-Path $outDir 'linuxclient.go.log'
    foreach ($f in $results, $console, $errLog, $goLog) { Remove-Item -LiteralPath $f -Force -ErrorAction Ignore }

    $limitMin = if ($env:LINUXCLIENTMATRIX_LIMIT_MIN) { [int]$env:LINUXCLIENTMATRIX_LIMIT_MIN } else { 15 }
    $setup = @{}
    foreach ($k in $LinuxClientMatrixSetup.Keys) { $setup[$k] = $LinuxClientMatrixSetup[$k] }
    if ($env:LINUXCLIENTMATRIX_SETUP) { foreach ($e in ($env:LINUXCLIENTMATRIX_SETUP | ConvertFrom-Json -AsHashtable).GetEnumerator()) { $setup[$e.Key] = $e.Value } }
    $all = @(Get-LinuxClientTestNames -Smoke $LinuxClientMatrixSmoke -Extra $LinuxClientMatrixExtra -EnvExtra "$env:LINUXCLIENTMATRIX_EXTRA" -SetupNames @($setup.Keys))
    $runRegex = '^(' + ($all -join '|') + ')$'
    $container = "tfdocker-linuxclient-$PID"
    $config = Join-Path $outDir 'config.json'
    [ordered]@{ OutDir = $outDir; RunRegex = $runRegex; ContainerName = $container; TestTimeoutMin = 12; Setup = $setup } |
        ConvertTo-Json -Depth 8 | Set-Content -LiteralPath $config -Encoding utf8
    $started = Get-Date
    $timedOut = $false; $exit = 1
    try {
        Write-Build Cyan "LinuxClientMatrix: $($all.Count) tests, limit $limitMin min"
        $proc = Start-Process -FilePath 'pwsh' -PassThru -NoNewWindow -RedirectStandardOutput $console -RedirectStandardError $errLog -ArgumentList @(
            '-NoProfile', '-File', (Join-Path $harness 'Invoke-E2E.ps1'), '-Script', (Join-Path $harness 'linuxclient/Invoke-LinuxClient.ps1'),
            '-Log', $goLog, '-ScriptArgs', $config)
        $timedOut = -not $proc.WaitForExit($limitMin * 60 * 1000)
        if ($timedOut) {
            if ($IsWindows) { & taskkill.exe /PID $proc.Id /T /F *> $null } else { & pkill -KILL -P $proc.Id *> $null; Stop-Process -Id $proc.Id -Force -ErrorAction Ignore }
            $proc.WaitForExit(30000) | Out-Null
            $exit = 124
        } else { $exit = $proc.ExitCode }
    } finally {
        # Always remove the client container (on the host daemon) and leave the harness down.
        $savedHost = $env:DOCKER_HOST; Remove-Item Env:DOCKER_HOST -ErrorAction Ignore
        try { & docker rm -f $container *> $null } catch {} finally { if ($savedHost) { $env:DOCKER_HOST = $savedHost } }
        & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
    }

    $goText = if (Test-Path -LiteralPath $goLog) { @(Get-Content -LiteralPath $goLog) } else { @() }
    $goVersion = ''; $tf = ''; $image = ''
    foreach ($l in $goText) { if ($l -match '^linuxclient: go=(\S+) terraform=(\S+) image=(\S+)') { $goVersion = $Matches[1]; $tf = $Matches[2]; $image = $Matches[3]; break } }
    $totalSecs = [int]((Get-Date) - $started).TotalSeconds
    $lines = Get-LinuxClientResultLines -Names $all -GoText $goText -GoVersion $goVersion -TerraformVersion $tf -Image $image `
        -Seconds $totalSecs -Exit $exit -TimedOut $timedOut -LimitMin $limitMin -GoLogName (Split-Path -Leaf $goLog)
    Set-Content -LiteralPath $results -Value $lines -Encoding utf8
    Write-Build White "LinuxClientMatrix results: $results"
    foreach ($l in $lines) { Write-Build ($(if ($l -match 'status=fail|exit=[1-9]') { 'Red' } else { 'Green' })) $l }
    # A failing test does not fail the task: the result lines are the product.
}
