# PodmanMatrix: the provider against the Docker-compatible API of Podman (rootful `podman system service` on the opt-in
# `podman` node of the dind harness, tcp://127.0.0.1:12388, TF_ACC_PODMAN_HOST). Dot-sourced by
# terraform-provider-docker.build.ps1. Not part of the default task, PreRelease or CI (it needs the harness, the
# network and a quay.io pull); cap 45 minutes (Invoke-Logged -CapMinutes 45). Verification row
# connect.podman-socket-docker-compatible-api records its result through reference/verification/verification.py --record.
#
# One Invoke-E2E -Podman run (DOCKER_HOST pointed at the Podman node) over the smoke set plus two informational probes.
# Results: test/harness/.logs/podmanmatrix/results.txt, a header line
#   podman header version=<v> api=<a> ...
# then one line per test:
#   podman test=<name> status=pass|fail|not-supported seconds=N note=...
# The probes are expected not to apply to Podman and are classified not-supported (never fail) from the explicit list
# below; one that unexpectedly passes is recorded as pass with a note.
#
# Two passes: the rootful service (tcp://127.0.0.1:12388, lines `podman ...`) and the rootless service of the same node
# (user `podman`, uid 1000, tcp://127.0.0.1:12389, Invoke-E2E -PodmanRootless; lines `podman-rootless ...`). Same tests in both.

# Same smoke set as EngineMatrix.
$PodmanMatrixSmoke = @(
    'TestAccConnectVerify_minAPIVersionFloor', 'TestAccConnectVerify_apiVersionPin',
    'TestAccContainer_basic', 'TestAccNetwork_basic', 'TestAccVolume_basic', 'TestAccImagePull', 'TestAccComposeLocal', 'TestAccImageBuildRun'
)
# Informational probes: test name -> why it is not supported on Podman.
$PodmanMatrixNotSupported = [ordered]@{
    'TestAccSwarmInit_basic' = 'Podman has no Swarm mode (POST /swarm/init is not implemented)'
    'TestAccImageBuildKit'   = 'Podman has no BuildKit daemon API (POST /build ignores version=2 and /session is not served)'
}

# Synopsis: The smoke set plus Swarm and BuildKit probes against the harness Podman node; one result line per test under test/harness/.logs/podmanmatrix.
task PodmanMatrix {
    $allLines = [System.Collections.Generic.List[string]]::new()
    foreach ($rootless in $false, $true) {
    $tag = if ($rootless) { 'podman-rootless' } else { 'podman' }
    $harness = Join-Path $BuildRoot 'test/harness'
    $outDir = Join-Path $harness '.logs/podmanmatrix'
    $null = New-Item -ItemType Directory -Force $outDir
    $results = Join-Path $outDir 'results.txt'
    $console = Join-Path $outDir "$tag.console.log"
    $errLog = Join-Path $outDir "$tag.console.err.log"
    $goLog = Join-Path $outDir "$tag.go.log"
    foreach ($f in $console, $errLog, $goLog) { Remove-Item -LiteralPath $f -Force -ErrorAction Ignore }

    # Hard time limit, minutes (PODMANMATRIX_LIMIT_MIN overrides).
    $limitMin = if ($env:PODMANMATRIX_LIMIT_MIN) { [int]$env:PODMANMATRIX_LIMIT_MIN } else { 15 }
    $all = @($PodmanMatrixSmoke) + @($PodmanMatrixNotSupported.Keys)
    $runRegex = '^(' + ($all -join '|') + ')$'
    $started = Get-Date
    $timedOut = $false; $exit = 1
    try {
        Write-Build Cyan "PodmanMatrix: $($all.Count) tests, limit $limitMin min"
        $proc = Start-Process -FilePath 'pwsh' -PassThru -NoNewWindow -RedirectStandardOutput $console -RedirectStandardError $errLog -ArgumentList @(
            '-NoProfile', '-File', (Join-Path $harness 'Invoke-E2E.ps1'), $(if ($rootless) { '-PodmanRootless' } else { '-Podman' }), '-Run', $runRegex, '-Timeout', '12m', '-Log', $goLog)
        $timedOut = -not $proc.WaitForExit($limitMin * 60 * 1000)
        if ($timedOut) {
            # Kill the whole process tree (Invoke-E2E, go test, the test binary, terraform).
            if ($IsWindows) { & taskkill.exe /PID $proc.Id /T /F *> $null } else { & pkill -KILL -P $proc.Id *> $null; Stop-Process -Id $proc.Id -Force -ErrorAction Ignore }
            $proc.WaitForExit(30000) | Out-Null
            $exit = 124
        } else { $exit = $proc.ExitCode }
    } finally {
        # Always leave the harness down, whatever Invoke-E2E did.
        & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
    }

    $version = ''; $api = ''
    $m = Select-String -LiteralPath $console -Pattern '^podman: Version (\S+) API (\S+)' -ErrorAction Ignore | Select-Object -First 1
    if ($m) { $version = $m.Matches[0].Groups[1].Value; $api = $m.Matches[0].Groups[2].Value }
    $totalSecs = [int]((Get-Date) - $started).TotalSeconds
    $goText = if (Test-Path -LiteralPath $goLog) { Get-Content -LiteralPath $goLog } else { @() }
    $lines = [System.Collections.Generic.List[string]]::new()
    $header = "$tag header version=$version api=$api seconds=$totalSecs exit=$exit"
    if ($timedOut) { $header += " note=TIMED OUT after $limitMin min (hard limit), process tree killed, harness torn down" }
    if (-not $goText) { $header += ' note=no go test output (the harness or the podman node did not come up, see podman.console.log)' }
    $lines.Add($header)

    foreach ($t in $all) {
        $res = $null; $secs = 0
        foreach ($l in $goText) { if ($l -match "^--- (PASS|FAIL|SKIP): $t \(([0-9.]+)s\)") { $res = $Matches[1]; $secs = [int][math]::Round([double]$Matches[2]); break } }
        $why = $PodmanMatrixNotSupported[$t]
        $note = ''
        if ($why) {
            switch ($res) {
                'PASS' { $status = 'pass'; $note = "unexpectedly passed (expected not-supported: $why)" }
                default { $status = 'not-supported'; $note = $why + $(if ($res -eq 'SKIP') { '; test skipped' } elseif (-not $res) { '; no result in the go log' } else { '' }) }
            }
        } else {
            switch ($res) {
                'PASS' { $status = 'pass' }
                'SKIP' { $status = 'fail'; $note = 'skipped (the test did not verify anything on Podman)' }
                'FAIL' { $status = 'fail'; $note = "see $(Split-Path -Leaf $goLog)" }
                default { $status = 'fail'; $note = $(if ($timedOut) { 'no result: run timed out' } else { "no result in the go log (see $(Split-Path -Leaf $goLog))" }) }
            }
        }
        $lines.Add("$tag test=$t status=$status seconds=$secs note=$note")
    }
    foreach ($l in $lines) { $allLines.Add($l) }
    Set-Content -LiteralPath $results -Value $allLines -Encoding utf8
    Write-Build White "PodmanMatrix results ($tag): $results"
    foreach ($l in $lines) { Write-Build ($(if ($l -match 'status=fail') { 'Red' } else { 'Green' })) $l }
    }
    # A failing test does not fail the task: the result lines are the product.
}

# The agent stack guide (examples/guides/agent-on-podman) applied on the harness Podman node, eight named checks (a to h),
# results in test/harness/.logs/podman-agent/agent-stack.<rootful|rootless>.results.txt. One harness run per service.
# No API key, login or token is used. Not part of the default task, PreRelease or CI; run through
# build/Invoke-Logged.ps1 (cap 15 minutes).
function Invoke-PodmanAgentPass([bool]$Rootless) {
    $mode = if ($Rootless) { 'rootless' } else { 'rootful' }
    $harness = Join-Path $BuildRoot 'test/harness'
    $out = Join-Path $harness '.logs/podman-agent'
    $null = New-Item -ItemType Directory -Force $out
    $xml = Join-Path $out "agent-$mode.xml"
    try {
        $e2e = Join-Path $harness 'Invoke-E2E.ps1'
        $runner = Join-Path $BuildRoot 'test/TfDockerTest/Invoke-PodmanAgentPester.ps1'
        $log = Join-Path $out "agent-$mode.go.log"
        $scriptArgs = @('-Mode', $mode, '-OutputXml', $xml)
        if ($Rootless) { & $e2e -PodmanRootless -Script $runner -ScriptArgs $scriptArgs -Log $log }
        else { & $e2e -Podman -Script $runner -ScriptArgs $scriptArgs -Log $log }
        if ($LASTEXITCODE) { throw "PodmanAgentTest ($mode): Invoke-E2E exited $LASTEXITCODE (results: $out)" }
    } finally {
        & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
    }
}

# Synopsis: examples/guides/agent-on-podman on the rootful Podman service of the harness: build three images, run the agent stack, checks a to h, destroy.
task PodmanAgentTest { Invoke-PodmanAgentPass $false }

# Synopsis: examples/guides/agent-on-podman on the rootless Podman service of the harness (user podman, uid 1000).
task PodmanAgentTestRootless { Invoke-PodmanAgentPass $true }
