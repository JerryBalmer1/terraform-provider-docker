# Verification status (reference/verification): the capability matrix, one results file per area that records what a
# deterministic check proved, and the generated VERIFICATION.md at the repo root.
# Dot-sourced by terraform-provider-docker.build.ps1, so it shares that script's variables and helpers.

# Synopsis: Rebuild the capability matrix (when the kreuzwerker clone is in temp/), seed reference/verification/results, validate them and write VERIFICATION.md.
task Verification {
    requires -Variable PythonExe
    $dir = Join-Path $RefDir 'verification'
    if (Test-Path (Join-Path $BuildRoot 'temp/terraform-provider-docker/docs')) {
        exec { & $PythonExe -I (Join-Path $dir 'build-matrix.py') }
    } else {
        Write-Build Yellow 'Verification: no kreuzwerker clone in temp/terraform-provider-docker; capability-matrix.csv kept as it is.'
    }
    exec { & $PythonExe -I (Join-Path $dir 'verification.py') } -ErrorMessage 'verification.py reported invalid results rows (ERR lines above).'
}

# Synopsis: Fail if a results row is invalid or VERIFICATION.md / results files are stale (writes nothing).
task VerificationCheck {
    requires -Variable PythonExe
    exec { & $PythonExe -I (Join-Path $RefDir 'verification/verification.py') --check } -ErrorMessage 'Verification is stale or invalid (lines above); run Invoke-Build Verification.'
}
