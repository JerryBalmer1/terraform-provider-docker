# SELinuxMatrix helper (dot-sourced by vm-up.ps1, vm-down.ps1 and build/selinuxmatrix.tasks.ps1).
# Runs one of the bash scripts in this folder as root in the Ubuntu WSL distro. The script is piped through `tr -d '\r'`
# because the checkout may use CRLF line endings. Arguments are passed positionally.
$SELinuxWslDistro = 'Ubuntu'
# The work directory lives inside WSL (ext4, fast for the qcow2 overlay); it holds the cached base image and, while the
# VM runs, <workdir>/run. Nothing of it is in the repository or under %TEMP%.
$SELinuxWslWork = '/var/lib/tpd-selinux'

function ConvertTo-WslPath {
    param([Parameter(Mandatory)][string]$Path)
    $full = [System.IO.Path]::GetFullPath($Path)
    if ($full -match '^([A-Za-z]):[\\/](.*)$') { return '/mnt/' + $Matches[1].ToLowerInvariant() + '/' + ($Matches[2] -replace '\\', '/') }
    return $full -replace '\\', '/'
}

# Runs <Script> (a bash script in this folder) in WSL with the arguments; returns the exit code. Output goes to the
# host (Write-Host) so a caller can capture it with -InformationVariable or ignore it.
function Invoke-SELinuxWslScript {
    param([Parameter(Mandatory)][string]$Script, [string[]]$ScriptArgs = @(), [switch]$Capture)
    $wslScript = ConvertTo-WslPath $Script
    $quoted = ($ScriptArgs | ForEach-Object { "'" + ($_ -replace "'", "'\''") + "'" }) -join ' '
    $out = & wsl.exe -d $SELinuxWslDistro -u root -- bash -c "tr -d '\r' < '$wslScript' | bash -s -- $quoted" 2>&1 | ForEach-Object { "$_" }
    $code = $LASTEXITCODE
    if ($Capture) { return [pscustomobject]@{ ExitCode = $code; Output = @($out) } }
    $out | ForEach-Object { Write-Host $_ }
    return [pscustomobject]@{ ExitCode = $code; Output = @($out) }
}
