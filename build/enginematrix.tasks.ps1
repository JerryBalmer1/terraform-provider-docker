# EngineMatrix: the provider against older Docker Engines and the rootless variant. Dot-sourced by
# terraform-provider-docker.build.ps1. Not part of the default task, PreRelease or CI (it needs the harness, the
# network and about 30 minutes); verification rows connect.older-engine-versions-24-x-25-x-26-x-27-x-28-x and
# connect.rootless-docker record its result through reference/verification/verification.py --record.

# The fixed smoke set: provider configure (api_version pin and min_api_version floor), container, network, volume,
# image pull, one compose (local mode) test. Anchored, so only these run.
$EngineMatrixSmoke = @(
    'TestAccConnectVerify_minAPIVersionFloor', 'TestAccConnectVerify_apiVersionPin',
    'TestAccContainer_basic', 'TestAccNetwork_basic', 'TestAccVolume_basic', 'TestAccImagePull', 'TestAccComposeLocal'
)
# 24.x is not run: the provider's default min_api_version is 1.44 and Engine 24 speaks 1.43 at most.
$EngineMatrixMajors = 25, 26, 27, 28

# Synopsis: The smoke set on the newest 25.x-28.x dind tags and the rootless variant of the pinned engine; one result line per engine under test/harness/.logs/enginematrix.
task EngineMatrix {
    $harness = Join-Path $BuildRoot 'test/harness'
    $outDir = Join-Path $harness '.logs/enginematrix'
    $null = New-Item -ItemType Directory -Force $outDir
    $results = Join-Path $outDir 'results.txt'
    Set-Content -LiteralPath $results -Value @() -Encoding utf8

    # Newest <major>.x.y-dind tag that exists: ask Docker Hub for candidates, newest first, confirm by pulling.
    $tags = [System.Collections.Generic.List[string]]::new()
    foreach ($major in $EngineMatrixMajors) {
        $candidates = @()
        try {
            $page = Invoke-RestMethod -Uri "https://hub.docker.com/v2/repositories/library/docker/tags?page_size=100&name=$major." -TimeoutSec 60
            $candidates = @($page.results.name | Where-Object { $_ -match "^$major\.\d+\.\d+-dind$" } |
                    Sort-Object { [version]($_ -replace '-dind$', '') } -Descending)
        } catch { Write-Warning "EngineMatrix: Docker Hub tag list for $major.x failed: $($_.Exception.Message)" }
        $picked = $null
        foreach ($c in $candidates) {
            & docker pull -q "docker:$c" *> $null
            if ($LASTEXITCODE -eq 0) { $picked = $c; break }
            Write-Warning "EngineMatrix: docker:$c does not pull, trying the next"
        }
        if ($picked) { $tags.Add($picked) } else {
            $line = "engine=$major.x status=fail note=no docker:$major.x.y-dind tag could be found and pulled"
            Add-Content -LiteralPath $results -Value $line -Encoding utf8; Write-Build Red $line
        }
    }
    # Rootless variant of the pinned default engine.
    $default = (Select-String -LiteralPath (Join-Path $harness 'docker-compose.yml') -Pattern 'HARNESS_DIND_IMAGE:-docker:([0-9.]+-dind)\}' | Select-Object -First 1).Matches[0].Groups[1].Value
    $tags.Add("$default-rootless")

    # Hard time limit per engine, minutes (ENGINEMATRIX_LIMIT_MIN overrides). ENGINEMATRIX_ONLY keeps only the tags containing that text.
    $limitMin = if ($env:ENGINEMATRIX_LIMIT_MIN) { [int]$env:ENGINEMATRIX_LIMIT_MIN } else { 15 }
    if ($env:ENGINEMATRIX_ONLY) { $tags = [System.Collections.Generic.List[string]]@($tags | Where-Object { $_ -like "*$($env:ENGINEMATRIX_ONLY)*" }) }
    $runRegex = '^(' + ($EngineMatrixSmoke -join '|') + ')$'
    $env:HARNESS_DIND_TAG_SAVED = $env:HARNESS_DIND_TAG
    try {
        foreach ($tag in $tags) {
            $started = Get-Date
            $safe = $tag -replace '[^A-Za-z0-9.-]', '_'
            $console = Join-Path $outDir "$safe.console.log"
            $goLog = Join-Path $outDir "$safe.go.log"
            Write-Build Cyan "EngineMatrix: docker:$tag"
            $env:HARNESS_DIND_TAG = $tag
            $pull = $true
            if ($tag -like '*-rootless') { & docker pull -q "docker:$tag" *> $null; $pull = ($LASTEXITCODE -eq 0) }
            $status = 'fail'; $note = ''
            if (-not $pull) { $note = "docker:$tag does not pull" } else {
                # Hard limit per engine: a stuck engine fails its row (and its process tree is killed) instead of hanging the run.
                $errLog = Join-Path $outDir "$safe.console.err.log"
                $proc = Start-Process -FilePath 'pwsh' -PassThru -NoNewWindow -RedirectStandardOutput $console -RedirectStandardError $errLog -ArgumentList @(
                    '-NoProfile', '-File', (Join-Path $harness 'Invoke-E2E.ps1'), '-Run', $runRegex, '-Timeout', '12m', '-Log', $goLog)
                $timedOut = -not $proc.WaitForExit($limitMin * 60 * 1000)
                if ($timedOut) {
                    & taskkill.exe /PID $proc.Id /T /F *> $null
                    $proc.WaitForExit(30000) | Out-Null
                    $exit = 124
                } else { $exit = $proc.ExitCode }
                $engine = ''
                $m = Select-String -LiteralPath $console -Pattern '^manager: Engine (\S+) API (\S+)' | Select-Object -First 1
                if ($m) { $engine = "Engine $($m.Matches[0].Groups[1].Value) API $($m.Matches[0].Groups[2].Value)" }
                $goText = if (Test-Path -LiteralPath $goLog) { Get-Content -LiteralPath $goLog } else { @() }
                $passed = @($goText | ForEach-Object { if ($_ -match '^--- PASS: (\S+)') { $Matches[1] } })
                $failed = @($goText | ForEach-Object { if ($_ -match '^--- FAIL: (\S+)') { $Matches[1] } })
                $skipped = @($goText | ForEach-Object { if ($_ -match '^--- SKIP: (\S+)') { $Matches[1] } })
                if ($exit -eq 0 -and $failed.Count -eq 0 -and $passed.Count -ge $EngineMatrixSmoke.Count - $skipped.Count -and $skipped.Count -eq 0) { $status = 'pass' }
                if ($timedOut) { $status = 'fail' }
                $note = "$engine; passed $($passed.Count)/$($EngineMatrixSmoke.Count)"
                if ($timedOut) { $note += "; TIMED OUT after $limitMin min (hard limit per engine), harness torn down" }
                if ($failed) { $note += "; failed: $($failed -join ',')" }
                if ($skipped) { $note += "; skipped: $($skipped -join ',')" }
                if (-not $goText) { $note += '; no go test output (the harness did not come up, see ' + (Split-Path -Leaf $console) + ')' }
                elseif ($exit -ne 0 -and -not $failed) { $note += "; Invoke-E2E exit $exit with no failed test (see $(Split-Path -Leaf $goLog))" }
            }
            $secs = [int]((Get-Date) - $started).TotalSeconds
            $line = "engine=docker:$tag status=$status seconds=$secs note=$note"
            Add-Content -LiteralPath $results -Value $line -Encoding utf8
            Write-Build ($(if ($status -eq 'pass') { 'Green' } else { 'Red' })) $line
            # Always leave the harness down before the next engine, whatever Invoke-E2E did.
            & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
        }
    } finally {
        $env:HARNESS_DIND_TAG = $env:HARNESS_DIND_TAG_SAVED
        Remove-Item Env:HARNESS_DIND_TAG_SAVED -ErrorAction Ignore
        if (-not $env:HARNESS_DIND_TAG) { Remove-Item Env:HARNESS_DIND_TAG -ErrorAction Ignore }
        & pwsh -NoProfile -File (Join-Path $harness 'scripts/harness-down.ps1') *> $null
    }
    Write-Build White "EngineMatrix results: $results"
    Get-Content -LiteralPath $results | ForEach-Object { Write-Build White $_ }
    # A failing engine does not fail the task: the result lines are the product, and the matrix keeps going.
}
