<#
.SYNOPSIS
  Extracts one version's section from CHANGELOG.md into a notes file.
.DESCRIPTION
  Takes the lines after the heading "## [X.Y.Z]" (matched as an exact prefix, so 0.2.0 does not match
  "## [0.2.0-rc1]") up to the next "## " heading, exclusive. CRLF and LF checkouts both work (output uses LF).
  An empty or whitespace-only section writes a "::error::" line and exits 1.
  Used by .github/workflows/release.yml and by Invoke-Build ReleaseCheck.
.PARAMETER Version
  X.Y.Z (a leading "v" is stripped).
.PARAMETER Changelog
  Path of CHANGELOG.md.
.PARAMETER Out
  Notes file to write.
#>
param(
    [Parameter(Mandatory)][string]$Version,
    [string]$Changelog = 'CHANGELOG.md',
    [Parameter(Mandatory)][string]$Out
)
$ErrorActionPreference = 'Stop'
$Version = $Version -replace '^v', ''
$prefix = "## [$Version]"
$found = $false
$notes = [System.Collections.Generic.List[string]]::new()
foreach ($line in [System.IO.File]::ReadAllLines($Changelog)) {
    if ($line.StartsWith('## ')) {
        if ($found) { break }
        if ($line.StartsWith($prefix)) { $found = $true; continue }
    }
    if ($found) { $notes.Add($line) }
}
$text = ($notes -join "`n")
if ($text.Trim().Length -eq 0) {
    Write-Output "::error::CHANGELOG.md has no non-empty section headed '## [$Version]'; add it before tagging."
    exit 1
}
[System.IO.File]::WriteAllText($Out, $text + "`n", (New-Object System.Text.UTF8Encoding($false)))
