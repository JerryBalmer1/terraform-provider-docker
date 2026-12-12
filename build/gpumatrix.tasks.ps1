# GpuMatrix: GPU container tests against Docker Desktop directly over its default endpoint (the named pipe on Windows),
# like TestAccNpipeSmoke: the dind harness has no GPU, so this task never starts or stops the harness. Dot-sourced by
# terraform-provider-docker.build.ps1. Opt-in: not part of the default task, PreRelease or CI (it needs an NVIDIA GPU
# and Docker Desktop with the nvidia runtime); Invoke-Logged cap 15 minutes.
#
# Gating: the task sets TF_ACC=1 and TF_ACC_GPU=1 (the tests skip without both), plus TF_ACC_GPU_IMAGE (default
# ubuntu, pulled by the task when absent: nvidia-smi is injected by the runtime), TF_ACC_GPU_UUID and TF_ACC_GPU_NAME
# from the host's nvidia-smi. The tests create and remove only tfacc-gpu-* containers. When `docker info` shows no
# nvidia runtime (or the daemon is unreachable) the task runs nothing and records every test as skipped (not applicable).
#
# Results: test/harness/.logs/gpumatrix/results.txt, a header line
#   gpu header docker=<v> api=<a> runtimes=<list> gpu=<name> seconds=N exit=N
# then one line per test:
#   gpu test=<name> status=pass|fail|skipped|rejected-by-daemon seconds=N note=...
# rejected-by-daemon: the test skipped with the REJECTED-BY-DAEMON marker, the note is the daemon's verbatim message.

$GpuMatrixTests = @('TestAccGpu_runsNvidiaSmi', 'TestAccGpu_deviceIDsKept', 'TestAccGpu_cdiRequest')

# Synopsis: GPU container tests (gpus, device_requests, CDI) against Docker Desktop over the named pipe; one result line per test under test/harness/.logs/gpumatrix.
task GpuMatrix {
    $outDir = Join-Path $BuildRoot 'test/harness/.logs/gpumatrix'
    $null = New-Item -ItemType Directory -Force $outDir
    $results = Join-Path $outDir 'results.txt'
    $goLog = Join-Path $outDir 'gpu.go.log'
    $errLog = Join-Path $outDir 'gpu.go.err.log'
    foreach ($f in $results, $goLog, $errLog) { Remove-Item -LiteralPath $f -Force -ErrorAction Ignore }
    $started = Get-Date
    $limitMin = if ($env:GPUMATRIX_LIMIT_MIN) { [int]$env:GPUMATRIX_LIMIT_MIN } else { 12 }

    function Get-GpuNative([string]$Exe, [string[]]$Arguments) {
        try { $o = & $Exe @Arguments 2>$null; if ($LASTEXITCODE -eq 0) { return (($o | Out-String).Trim()) } } catch { }
        return ''
    }
    $dockerVer = Get-GpuNative 'docker' @('version', '--format', '{{.Server.Version}}')
    $api = Get-GpuNative 'docker' @('version', '--format', '{{.Server.APIVersion}}')
    $rtJson = Get-GpuNative 'docker' @('info', '--format', '{{json .Runtimes}}')
    $runtimes = @()
    if ($rtJson) { try { $runtimes = @(($rtJson | ConvertFrom-Json).PSObject.Properties.Name) } catch { } }
    $smi = Get-GpuNative 'nvidia-smi' @('--query-gpu=name,uuid', '--format=csv,noheader')
    $gpuName = ''; $gpuUuid = ''
    if ($smi) { $first = ($smi -split "`n")[0] -split ',\s*'; $gpuName = $first[0].Trim(); if ($first.Count -gt 1) { $gpuUuid = $first[1].Trim() } }

    $lines = [System.Collections.Generic.List[string]]::new()
    $header = { param($exit, $note) $h = "gpu header docker=$dockerVer api=$api runtimes=$($runtimes -join ',') gpu=$gpuName seconds=$([int]((Get-Date) - $started).TotalSeconds) exit=$exit"; if ($note) { $h += " note=$note" }; $h }

    if (-not $dockerVer -or $runtimes -notcontains 'nvidia') {
        $why = if (-not $dockerVer) { 'Docker Desktop is not reachable' } else { 'docker info lists no nvidia runtime' }
        $lines.Add((& $header 0 "not applicable: $why"))
        foreach ($t in $GpuMatrixTests) { $lines.Add("gpu test=$t status=skipped seconds=0 note=not applicable: $why") }
        Set-Content -LiteralPath $results -Value $lines -Encoding utf8
        Write-Build Yellow "GpuMatrix: not applicable ($why); results: $results"
        return
    }

    $image = if ($env:TF_ACC_GPU_IMAGE) { $env:TF_ACC_GPU_IMAGE } else { 'ubuntu' }
    & docker image inspect $image *> $null
    if ($LASTEXITCODE -ne 0) { Write-Build Cyan "GpuMatrix: pulling $image"; & docker pull $image *> $null }

    $saved = @{}
    $envSet = [ordered]@{ TF_ACC = '1'; TF_ACC_GPU = '1'; TF_ACC_GPU_IMAGE = $image; TF_ACC_GPU_UUID = $gpuUuid; TF_ACC_GPU_NAME = $gpuName; DOCKER_HOST = '' }
    foreach ($k in $envSet.Keys) { $saved[$k] = [Environment]::GetEnvironmentVariable($k); [Environment]::SetEnvironmentVariable($k, $envSet[$k]) }
    $timedOut = $false; $exit = 1
    try {
        Write-Build Cyan "GpuMatrix: $($GpuMatrixTests.Count) tests on $gpuName, limit $limitMin min"
        $runRegex = '^(' + ($GpuMatrixTests -join '|') + ')$'
        $proc = Start-Process -FilePath 'go' -PassThru -NoNewWindow -WorkingDirectory $BuildRoot -RedirectStandardOutput $goLog -RedirectStandardError $errLog -ArgumentList @(
            'test', '-run', $runRegex, './internal/provider', '-count=1', '-v', '-timeout', "$($limitMin)m")
        $timedOut = -not $proc.WaitForExit($limitMin * 60 * 1000)
        if ($timedOut) {
            # Kill the whole process tree (go test, the test binary, terraform).
            if ($IsWindows) { & taskkill.exe /PID $proc.Id /T /F *> $null } else { & pkill -KILL -P $proc.Id *> $null; Stop-Process -Id $proc.Id -Force -ErrorAction Ignore }
            $proc.WaitForExit(30000) | Out-Null
            $exit = 124
        } else { $exit = $proc.ExitCode }
    } finally {
        foreach ($k in $saved.Keys) { [Environment]::SetEnvironmentVariable($k, $saved[$k]) }
    }

    $goText = if (Test-Path -LiteralPath $goLog) { @(Get-Content -LiteralPath $goLog) } else { @() }
    $hdr = & $header $exit ''
    if ($timedOut) { $hdr += " note=TIMED OUT after $limitMin min (hard limit), process tree killed" }
    if (-not $goText) { $hdr += ' note=no go test output (see gpu.go.err.log)' }
    $lines.Add($hdr)
    foreach ($t in $GpuMatrixTests) {
        $res = $null; $secs = 0; $idx = -1
        for ($i = 0; $i -lt $goText.Count; $i++) {
            if ($goText[$i] -match "^\s*--- (PASS|FAIL|SKIP): $t \(([0-9.]+)s\)") { $res = $Matches[1]; $secs = [int][math]::Round([double]$Matches[2]); $idx = $i; break }
        }
        $note = ''
        # The t.Skip text is a log line "    file.go:N: <reason>" printed under the --- SKIP line.
        $skipText = ''
        if ($res -in 'SKIP', 'FAIL' -and $idx -ge 0) {
            # With -v the log lines come between "=== RUN <t>" and "--- <RES>: <t>".
            $body = @(); for ($j = $idx - 1; $j -ge 0 -and $goText[$j] -match '^\s{4}'; $j--) { $body = @($goText[$j].Trim()) + $body }
            $skipText = ($body -join ' ') -replace '^[^ ]+\.go:\d+: ', ''
        }
        switch ($res) {
            'PASS' { $status = 'pass' }
            'SKIP' {
                if ($skipText -match 'REJECTED-BY-DAEMON: (.*)$') { $status = 'rejected-by-daemon'; $note = $Matches[1] }
                else { $status = 'skipped'; $note = $skipText }
            }
            'FAIL' { $status = 'fail'; $note = "see $(Split-Path -Leaf $goLog)" }
            default { $status = 'fail'; $note = $(if ($timedOut) { 'no result: run timed out' } else { "no result in the go log (see $(Split-Path -Leaf $goLog))" }) }
        }
        if ($t -eq 'TestAccGpu_deviceIDsKept' -and $status -eq 'pass') { $note = 'only one GPU ID could be exercised (single GPU)' }
        $lines.Add("gpu test=$t status=$status seconds=$secs note=$note")
    }
    Set-Content -LiteralPath $results -Value $lines -Encoding utf8
    Write-Build White "GpuMatrix results: $results"
    foreach ($l in $lines) { Write-Build ($(if ($l -match 'status=fail') { 'Red' } else { 'Green' })) $l }
    # A failing test does not fail the task: the result lines are the product.
}
