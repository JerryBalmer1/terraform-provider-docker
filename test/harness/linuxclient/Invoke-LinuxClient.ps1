#Requires -Version 7.0
<#
.SYNOPSIS
  Body of Invoke-Build LinuxClientMatrix: runs under `Invoke-E2E.ps1 -Script` (harness up, .env loaded, TF_ACC=1,
  DOCKER_HOST = the harness manager). Builds the linux/amd64 provider test binary, then runs it inside a Linux container
  on the harness network, so provider, Terraform, HOME, USER and paths are Linux end to end.
.NOTES
  Everything it prints goes to the go log (Invoke-E2E tees it); lines starting "linuxclient:" are read by the task.
#>
[CmdletBinding()]
param(
    # JSON file written by the task: { OutDir, RunRegex, ContainerName, TestTimeoutMin,
    #   Setup: { "<TestName>": { "Env": {..}, "DockerArgs": [..], "Pre": "<script path>" } } }
    [Parameter(Mandatory)][string]$Config
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '../../..')).Path
$Harness = Join-Path $RepoRoot 'test/harness'

# The host daemon runs the client container; the daemon under test is the manager, reached by name from inside.
$cfg = Get-Content -LiteralPath $Config -Raw | ConvertFrom-Json -AsHashtable
$OutDir = $cfg.OutDir; $RunRegex = $cfg.RunRegex; $ContainerName = $cfg.ContainerName; $TestTimeoutMin = $cfg.TestTimeoutMin
function ConvertTo-MountPath([string]$p) { $p -replace '\\', '/' }
$harnessHost = $env:DOCKER_HOST
Remove-Item Env:DOCKER_HOST -ErrorAction Ignore

# Base image: the dind image the harness already pins (no new pin). Terraform version: harness-up's.
$compose = Get-Content -LiteralPath (Join-Path $Harness 'docker-compose.yml') -Raw
$image = if ($env:HARNESS_DIND_IMAGE) { $env:HARNESS_DIND_IMAGE } elseif ($compose -match '\$\{HARNESS_DIND_IMAGE:-([^}]+)\}') { $Matches[1] } else { throw 'cannot find the dind image default in docker-compose.yml' }
$tfVersion = $env:HARNESS_TF_VERSION
if (-not $tfVersion) {
    $up = Get-Content -LiteralPath (Join-Path $Harness 'scripts/harness-up.ps1') -Raw
    if ($up -match "HARNESS_TF_VERSION\) \{ \`$env:HARNESS_TF_VERSION \} else \{ '([0-9.]+)' \}") { $tfVersion = $Matches[1] } else { throw 'cannot find the Terraform default in harness-up.ps1' }
}
$goVersion = (& go env GOVERSION).Trim()
Write-Host "linuxclient: go=$goVersion terraform=$tfVersion image=$image"

# Linux terraform, cached git-ignored under test/harness/.bin/linux (SHA256-checked like harness-up).
$tfDir = Join-Path $Harness ".bin/linux/terraform_$tfVersion"
$tfBin = Join-Path $tfDir 'terraform'
if (-not (Test-Path -LiteralPath $tfBin)) {
    $zipName = "terraform_${tfVersion}_linux_amd64.zip"
    $base = "https://releases.hashicorp.com/terraform/$tfVersion"
    New-Item -ItemType Directory -Force $tfDir | Out-Null
    $zip = Join-Path $tfDir $zipName
    Write-Host "linuxclient: downloading $base/$zipName"
    Invoke-WebRequest -Uri "$base/$zipName" -OutFile $zip -UseBasicParsing
    $sums = (Invoke-WebRequest -Uri "$base/terraform_${tfVersion}_SHA256SUMS" -UseBasicParsing).Content
    if ($sums -is [byte[]]) { $sums = [System.Text.Encoding]::ASCII.GetString($sums) }
    $want = ($sums -split "`n" | Where-Object { $_ -match "\s$([regex]::Escape($zipName))\s*$" } | Select-Object -First 1) -replace '\s.*$', ''
    $got = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLowerInvariant()
    if (-not $want -or $got -ne $want.ToLowerInvariant()) {
        Remove-Item -LiteralPath $tfDir -Recurse -Force -ErrorAction SilentlyContinue
        throw "SHA256 mismatch for $zipName (got $got, want $want)"
    }
    Expand-Archive -LiteralPath $zip -DestinationPath $tfDir -Force
    Remove-Item -LiteralPath $zip -Force
}

# The linux/amd64 test binary (go test -c), built on the host.
$binDir = Join-Path $OutDir 'bin'
New-Item -ItemType Directory -Force $binDir | Out-Null
$testBin = Join-Path $binDir 'provider.test'
Push-Location $RepoRoot
try {
    $env:GOOS = 'linux'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    Write-Host 'linuxclient: go test -c (linux/amd64, CGO_ENABLED=0)'
    & go test -c -o $testBin ./internal/provider
    if ($LASTEXITCODE -ne 0) { throw "go test -c failed ($LASTEXITCODE)" }
} finally {
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction Ignore
    Pop-Location
}

# The harness network: the compose project's swarmnet.
$net = (& docker network ls --filter 'label=com.docker.compose.project=tfdocker-e2e' --filter 'label=com.docker.compose.network=swarmnet' --format '{{.Name}}' | Select-Object -First 1)
if (-not $net) { $net = 'tfdocker-e2e_swarmnet' }

# Environment of the tests as seen from inside the harness network (names, not the host's 127.0.0.1 ports).
$cenv = [ordered]@{
    TF_ACC = '1'; TF_ACC_LINUX_CLIENT = '1'
    DOCKER_HOST = 'tcp://manager:2375'
    TF_ACC_REGISTRY = 'manager:12380'
    TF_ACC_REGISTRY_NODES = 'manager:12380'
    TF_ACC_TERRAFORM_PATH = '/tmp/tf/terraform'
    TF_ACC_TERRAFORM_VERSION = $tfVersion
    HOME = '/root'; USER = 'root'
}
foreach ($k in 'TF_ACC_SEEDED_IMAGES', 'TF_ACC_SKIP_INTERNET', 'TPD_ACC_INTERNET') {
    $v = [Environment]::GetEnvironmentVariable($k)
    if ($v) { $cenv[$k] = $v }
}
$extraArgs = [System.Collections.Generic.List[string]]::new()
$setup = $cfg.Setup
foreach ($name in $setup.Keys) {
    $s = $setup[$name]
    # Pre: a PowerShell script run on the host (harness up, harness env loaded); each stdout line NAME=value becomes a container env var.
    if ($s.ContainsKey('Pre') -and $s.Pre) {
        foreach ($l in (& pwsh -NoProfile -File $s.Pre)) { if ("$l" -match '^([A-Za-z_][A-Za-z0-9_]*)=(.*)$') { $cenv[$Matches[1]] = $Matches[2] } }
    }
    if ($s.ContainsKey('Env') -and $s.Env) { foreach ($k in $s.Env.Keys) { $cenv[$k] = "$($s.Env[$k])" } }
    if ($s.ContainsKey('DockerArgs') -and $s.DockerArgs) { foreach ($a in $s.DockerArgs) { $extraArgs.Add("$a") } }
}

$runArgs = @('run', '--rm', '--name', $ContainerName, '--network', $net, '--entrypoint', 'sh',
    '-v', "$(ConvertTo-MountPath $RepoRoot):/repo:ro", '-v', "$(ConvertTo-MountPath $testBin):/in/provider.test:ro", '-v', "$(ConvertTo-MountPath $tfBin):/in/terraform:ro", '-w', '/src/internal/provider')
foreach ($k in $cenv.Keys) { $runArgs += @('-e', "$k=$($cenv[$k])") }
$runArgs += $extraArgs
$script = 'echo "linuxclient: kernel=$(uname -sr)"; mkdir -p /src && cd /repo && for e in * .[!.]*; do case $e in .git|test|.logs) ;; *) cp -a "$e" /src/ ;; esac; done; ln -s /repo/test /src/test; cd /src/internal/provider; mkdir -p /tmp/tf && cp /in/terraform /tmp/tf/terraform && chmod +x /tmp/tf/terraform && cp /in/provider.test /tmp/provider.test && chmod +x /tmp/provider.test && exec /tmp/provider.test -test.run "$LC_RUN" -test.v -test.count=1 -test.timeout ' + "${TestTimeoutMin}m"
$runArgs += @('-e', "LC_RUN=$RunRegex", $image, '-c', $script)
Write-Host "linuxclient: docker run $ContainerName on $net"
$ErrorActionPreference = 'Continue'
try {
    & docker @runArgs 2>&1 | ForEach-Object { "$_" }
    $code = $LASTEXITCODE
} finally {
    & docker rm -f $ContainerName *> $null
    if ($harnessHost) { $env:DOCKER_HOST = $harnessHost }
}
Write-Host "linuxclient: container exit $code"
exit $code
