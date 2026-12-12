# VulnCheck: govulncheck over ./... , dot-sourced by terraform-provider-docker.build.ps1. In $PreReleaseTasks and in the
# weekly .github/workflows/drift.yml; not in the default task (it needs the network for the vulnerability database).
#
# govulncheck runs as `go run golang.org/x/vuln/cmd/govulncheck@<version>` (go.mod is not touched; the module cache holds
# the tool). Its `-format json` stream goes to test/harness/.logs/vulncheck/govulncheck.json (git-ignored) and
# tools/vulncheck reads it: a finding whose trace starts at a function (symbol level: this module can call the
# vulnerable code) fails the task; package-level and module-level findings (imported or required, never called) are
# printed with their OSV id and fixed version and do not fail.

# Pinned in reference/SOURCES.md (PinCheck).
$GovulncheckVersion = 'v1.11.0'

# Synopsis: govulncheck (golang.org/x/vuln, version pinned in reference/SOURCES.md) over ./...; fails on a finding whose trace reaches called code, prints imported-only and required-only findings with OSV ids. Needs the network.
task VulnCheck {
    requires -Variable GoExe
    $dir = Join-Path $BuildRoot 'test/harness/.logs/vulncheck'
    New-Item -ItemType Directory -Force $dir | Out-Null
    $json = Join-Path $dir 'govulncheck.json'
    $err = Join-Path $dir 'govulncheck.err.log'
    Remove-Item $json, $err -ErrorAction Ignore
    Write-Build Cyan "VulnCheck: govulncheck $GovulncheckVersion ./..."
    & $GoExe run "golang.org/x/vuln/cmd/govulncheck@$GovulncheckVersion" -format json ./... > $json 2> $err
    $code = $LASTEXITCODE
    # In json mode govulncheck exits 0 even with findings; a non-zero exit, or no output, means it could not run
    # (no network for the module or the vulnerability database, a build error).
    if ($code -ne 0 -or -not (Test-Path $json) -or (Get-Item $json).Length -eq 0) {
        if (Test-Path $err) { Get-Content $err -Tail 30 | ForEach-Object { Write-Build Yellow $_ } }
        throw "VulnCheck: govulncheck could not run (exit $code). It needs the network to fetch govulncheck $GovulncheckVersion and the vulnerability database (vuln.go.dev). See $err"
    }
    exec { & $GoExe run ./tools/vulncheck $json } -ErrorMessage 'VulnCheck: vulnerable code is reachable from this module (CALLED lines above). Update the module, or fix the call.'
}
