<#
.SYNOPSIS
  Checks that the release workflow hands the extracted CHANGELOG notes to the GoReleaser publish step.
.DESCRIPTION
  Prints one "NOTES:" line per problem and exits 1 on any (0 when clean). Text-based, no YAML module needed.
  v0.2.0 and v0.3.0 shipped an empty release body because .goreleaser.yml had "changelog: disable: true":
  GoReleaser reads --release-notes inside its changelog pipe, so a disabled changelog silently drops the file.
  Rules:
    1. A step runs Get-ReleaseNotes.ps1 and writes NAME=<path> to GITHUB_ENV (or GITHUB_OUTPUT).
    2. The GoReleaser step's args carry "--release-notes" followed by a reference to that NAME.
    3. .goreleaser.yml: the changelog block is not disabled, and the release block has no disable and no
       mode keep-existing.
    4. No step after the extract step edits or recreates the release body (gh release edit/create, --notes).
.PARAMETER Workflow
  Path of release.yml.
.PARAMETER Goreleaser
  Path of .goreleaser.yml.
#>
param(
    [Parameter(Mandatory)][string]$Workflow,
    [Parameter(Mandatory)][string]$Goreleaser
)
$ErrorActionPreference = 'Stop'
$problems = [System.Collections.Generic.List[string]]::new()
$wf = [System.IO.File]::ReadAllText($Workflow) -replace "`r", ''
$gr = [System.IO.File]::ReadAllText($Goreleaser) -replace "`r", ''
$wfCode = ($wf -split "`n" | Where-Object { $_ -notmatch '^\s*#' }) -join "`n"

$extract = [regex]::Match($wfCode, '(?s)Get-ReleaseNotes\.ps1.*?"?(\w+)=\$\w+"?\s*>>\s*\$env:GITHUB_(ENV|OUTPUT)')
if (-not $extract.Success) {
    $problems.Add("${Workflow}: no step runs Get-ReleaseNotes.ps1 and writes NAME=<notes path> to GITHUB_ENV or GITHUB_OUTPUT.")
}
else {
    $name = $extract.Groups[1].Value
    $argsM = [regex]::Match($wfCode, '(?m)^\s*args:\s*(.*release.*)$')
    if (-not $argsM.Success) { $problems.Add("${Workflow}: no goreleaser 'args: release ...' line.") }
    elseif ($argsM.Groups[1].Value -notmatch ('--release-notes\s+\$\{\{\s*(env\.' + $name + '|steps\.\w+\.outputs\.' + $name + ')\s*\}\}')) {
        $problems.Add("${Workflow}: goreleaser args do not pass --release-notes `${{ env.$name }} (got: $($argsM.Groups[1].Value.Trim())).")
    }
    if ($extract.Index -gt $argsM.Index -and $argsM.Success) { $problems.Add("${Workflow}: the notes extract step comes after the goreleaser step.") }
    $after = $wfCode.Substring($argsM.Index + [Math]::Max($argsM.Length, 0))
    if ($argsM.Success -and $after -match '(?m)gh\s+release\s+(edit|create)|--notes\b|--notes-file|--release-notes') {
        $problems.Add("${Workflow}: a step after goreleaser edits or recreates the release body ('$($Matches[0])').")
    }
}

$grCode = ($gr -split "`n" | Where-Object { $_ -notmatch '^\s*#' }) -join "`n"
if ($grCode -match '(?m)^changelog:\s*\n(\s+.*\n)*?\s+disable:\s*(true|"true"|''true'')') {
    $problems.Add("${Goreleaser}: 'changelog: disable: true' makes goreleaser ignore --release-notes (the release body stays empty).")
}
$rel = [regex]::Match($grCode, '(?m)^release:\s*\n((?:[ \t]+.*\n|\n)*)')
if ($rel.Success) {
    if ($rel.Groups[1].Value -match '(?m)^\s+disable:\s*(true|"true")') { $problems.Add("${Goreleaser}: release.disable is true.") }
    if ($rel.Groups[1].Value -match '(?m)^\s+mode:\s*keep-existing') { $problems.Add("${Goreleaser}: release.mode keep-existing keeps an empty existing body.") }
}
foreach ($p in $problems) { Write-Output "NOTES: $p" }
if ($problems.Count) { exit 1 }
