#Requires -Version 7.0
<#
.SYNOPSIS
  Bring up the dind harness (manager + 4 workers, registry:2, TLS registry,
  Hub mirror, TLS daemon), seed the registry and write test/harness/.env.

.DESCRIPTION
  PowerShell equivalent of harness-up.sh. Uses the same docker-compose.yml and
  writes test/harness/.env in the same `export NAME=value` format (so
  `source test/harness/.env` still works from bash). The variables are also
  set in the current PowerShell session ($env:), so dot-sourcing is not
  required. The docker CLI is used here, in the test harness only; the
  provider never shells out to it.

  Before `compose up` it generates a throwaway CA plus server and client
  certificates for the tlsnode daemon into test/harness/tls/ (.NET
  CertificateRequest; no openssl needed). It also installs Terraform
  $TerraformVersion (default 1.14.9, override with $env:HARNESS_TF_VERSION)
  into test/harness/.bin/ once (SHA256-checked against the release's
  SHA256SUMS) and exports TF_ACC_TERRAFORM_VERSION plus TF_ACC_TERRAFORM_PATH
  so terraform-plugin-testing does not download it again for every test. If
  the download fails only TF_ACC_TERRAFORM_VERSION is exported and
  terraform-plugin-testing installs that version itself. The docker compose
  release that reference/SOURCES.md pins (override $env:HARNESS_COMPOSE_VERSION)
  goes into the same .bin (SHA256-checked against checksums.txt) and
  TF_ACC_COMPOSE_CLI points at it, so TestAccComposeParity never depends on the
  compose that ships with Docker Desktop.

  After the daemons answer it:
  - copies the Docker Hub images in test/harness/seed-images.txt into the
    harness registry (pull on the manager through the Hub mirror, push as
    manager:12380/<ref>, remove the local tags) and exports the ones that
    worked as TF_ACC_SEEDED_IMAGES, so the tests pull from the local registry;
  - builds the tfacc plugin fixtures (test/harness/tfaccplugin, go build for
    linux) into test/harness/.plugins/{volume,csi}, pushes the no-op volume
    plugin to the harness registry and exports TF_ACC_PLUGIN (its reference),
    TF_ACC_PLUGIN_DIR, TF_ACC_CSI_PLUGIN and TF_ACC_CSI_PLUGIN_DIR (the CSI
    plugin is installed on the manager by harness-swarm-init, -SwarmInit pass);
  - asks the manager for one Docker Hub search result: TPD_ACC_INTERNET=1 when
    that works, TF_ACC_SKIP_INTERNET=1 when it does not.
  Each of these is best effort: a failure is a warning, and the tests that
  need the missing variable skip and say which one.
#>
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$HarnessDir  = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$ComposeFile = Join-Path $HarnessDir 'docker-compose.yml'
$EnvFile     = Join-Path $HarnessDir '.env'
$TlsDir      = Join-Path $HarnessDir 'tls'
$BinDir      = Join-Path $HarnessDir '.bin'
$PluginsDir  = Join-Path $HarnessDir '.plugins'
$SeedFile    = Join-Path $HarnessDir 'seed-images.txt'
$RepoRoot    = (Resolve-Path (Join-Path $HarnessDir '../..')).Path
$TerraformVersion = if ($env:HARNESS_TF_VERSION) { $env:HARNESS_TF_VERSION } else { '1.14.9' }

# Forward slashes: Go accepts them on Windows, and bash `source .env` does not
# eat them the way it eats backslashes.
function ConvertTo-SlashPath([string]$p) { $p -replace '\\', '/' }

# Same values, same order as harness-up.sh.
$HarnessEnv = [ordered]@{
    DOCKER_HOST              = 'tcp://127.0.0.1:12375'
    DOCKER_WORKER1_HOST      = 'tcp://127.0.0.1:12376'
    DOCKER_WORKER2_HOST      = 'tcp://127.0.0.1:12377'
    DOCKER_WORKER3_HOST      = 'tcp://127.0.0.1:12379'
    DOCKER_WORKER4_HOST      = 'tcp://127.0.0.1:12381'
    TF_ACC_CONTAINERD_HOST   = 'tcp://127.0.0.1:12383'
    E2E_MANAGER_ADDR         = 'manager:2377'
    E2E_ADVERTISE_ADDR       = 'eth0'
    TF_ACC_REGISTRY          = '127.0.0.1:12380'
    TF_ACC_REGISTRY_NODES    = 'manager:12380'
    TF_ACC_TLS_HOST          = 'tcp://127.0.0.1:12378'
    TF_ACC_TLS_CA            = ConvertTo-SlashPath (Join-Path $TlsDir 'ca.pem')
    TF_ACC_TLS_CERT          = ConvertTo-SlashPath (Join-Path $TlsDir 'cert.pem')
    TF_ACC_TLS_KEY           = ConvertTo-SlashPath (Join-Path $TlsDir 'key.pem')
    TF_ACC_TLS_CERT_PATH     = ConvertTo-SlashPath $TlsDir
    TF_ACC_TLS_REGISTRY      = '127.0.0.1:12382'
    TF_ACC_AUTH_REGISTRY     = '127.0.0.1:12384'
    TF_ACC_BUILDKIT_TLS_ADDR = 'tcp://127.0.0.1:12386'
    TF_ACC_HTTPS_PROXY       = 'http://127.0.0.1:12387'
    TF_ACC_TLS_HOST_BEHIND_PROXY = 'tcp://tlsnode:2376'
    TF_ACC_GPU_NODE_LABEL    = 'gpu=nvidia'
    TF_ACC_HARNESS_COMPOSE   = ConvertTo-SlashPath $ComposeFile
    TF_ACC_COMPOSE_CLI       = ''  # the pinned docker compose release binary, set below (Install-HarnessCompose)
    TF_ACC_TERRAFORM_VERSION = $TerraformVersion
}

if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
    throw 'harness-up: the docker CLI is not on PATH. Install Docker Desktop (or Docker Engine) first.'
}

# Fail fast if the HOST daemon (the one that runs the dind containers) is down.
# Check with the ambient context, not a stale DOCKER_HOST left by an earlier run.
$savedDockerHost = $env:DOCKER_HOST
if ($savedDockerHost -eq $HarnessEnv.DOCKER_HOST) { $env:DOCKER_HOST = $null }
. (Join-Path $PSScriptRoot 'HarnessDocker.ps1')
$dockerState = Ensure-HarnessDocker
$infoOut = $dockerState.Output
$infoExit = $dockerState.ExitCode
if (-not $dockerState.Ok) {
    $env:DOCKER_HOST = $savedDockerHost
    $msg = $dockerState.Output
    throw "harness-up: the Docker daemon is not reachable (docker info exit $infoExit). Start Docker Desktop / dockerd and retry. $($dockerState.Detail)`n$msg"
}
Write-Host "Host Docker daemon $(($infoOut | Out-String).Trim()) reachable."

# ---------------------------------------------------------------------------
# TLS material for tlsnode: CA, server cert (SAN tlsnode, localhost,
# 127.0.0.1), client cert. PKCS#1 RSA keys, PEM, same file names as the bash
# script (ca.pem/cert.pem/key.pem match DOCKER_CERT_PATH conventions).
function New-HarnessTls {
    param([string]$Dir)
    Add-Type -AssemblyName System.Security
    $X = 'System.Security.Cryptography.X509Certificates'
    if (-not (Test-Path -LiteralPath $Dir)) { New-Item -ItemType Directory -Path $Dir -Force | Out-Null }
    $sha256 = [System.Security.Cryptography.HashAlgorithmName]::SHA256
    $pkcs1  = [System.Security.Cryptography.RSASignaturePadding]::Pkcs1
    $now    = [DateTimeOffset]::UtcNow.AddDays(-1)
    $until  = [DateTimeOffset]::UtcNow.AddDays(30)

    $caKey = [System.Security.Cryptography.RSA]::Create(2048)
    $caReq = New-Object "$X.CertificateRequest" 'CN=tfdocker-e2e harness CA', $caKey, $sha256, $pkcs1
    $caReq.CertificateExtensions.Add((New-Object "$X.X509BasicConstraintsExtension" $true, $false, 0, $true))
    $caReq.CertificateExtensions.Add((New-Object "$X.X509KeyUsageExtension" ([System.Security.Cryptography.X509Certificates.X509KeyUsageFlags]'KeyCertSign, CrlSign'), $true))
    $caReq.CertificateExtensions.Add((New-Object "$X.X509SubjectKeyIdentifierExtension" $caReq.PublicKey, $false))
    $ca = $caReq.CreateSelfSigned($now, $until)

    function New-Leaf([string]$cn, [string]$ekuOid, [bool]$server) {
        $key = [System.Security.Cryptography.RSA]::Create(2048)
        $req = New-Object "$X.CertificateRequest" "CN=$cn", $key, $sha256, $pkcs1
        $req.CertificateExtensions.Add((New-Object "$X.X509BasicConstraintsExtension" $false, $false, 0, $true))
        $req.CertificateExtensions.Add((New-Object "$X.X509KeyUsageExtension" ([System.Security.Cryptography.X509Certificates.X509KeyUsageFlags]'DigitalSignature, KeyEncipherment'), $true))
        $oids = New-Object System.Security.Cryptography.OidCollection
        [void]$oids.Add((New-Object System.Security.Cryptography.Oid $ekuOid))
        $req.CertificateExtensions.Add((New-Object "$X.X509EnhancedKeyUsageExtension" $oids, $false))
        if ($server) {
            $san = New-Object "$X.SubjectAlternativeNameBuilder"
            $san.AddDnsName('tlsnode')
            $san.AddDnsName('localhost')
            $san.AddIpAddress([System.Net.IPAddress]::Parse('127.0.0.1'))
            $req.CertificateExtensions.Add($san.Build())
        }
        $serial = [byte[]]::new(16)
        [System.Security.Cryptography.RandomNumberGenerator]::Fill($serial)
        $serial[0] = $serial[0] -band 0x7F
        $cert = $req.Create($ca, $now, $until, $serial)
        return @{ Cert = $cert; Key = $key }
    }

    $srv = New-Leaf 'tlsnode' '1.3.6.1.5.5.7.3.1' $true
    $cli = New-Leaf 'tfdocker-e2e client' '1.3.6.1.5.5.7.3.2' $false
    $utf8 = [System.Text.UTF8Encoding]::new($false)
    $files = [ordered]@{
        'ca.pem'          = $ca.ExportCertificatePem()
        'server-cert.pem' = $srv.Cert.ExportCertificatePem()
        'server-key.pem'  = $srv.Key.ExportRSAPrivateKeyPem()
        'cert.pem'        = $cli.Cert.ExportCertificatePem()
        'key.pem'         = $cli.Key.ExportRSAPrivateKeyPem()
    }
    foreach ($name in $files.Keys) {
        [System.IO.File]::WriteAllText((Join-Path $Dir $name), (($files[$name] -replace "`r`n", "`n") + "`n"), $utf8)
    }
    Write-Host "Generated TLS material in $Dir (CA, server cert for tlsnode/localhost/127.0.0.1, client cert)."
}

# Reuse existing material: a running tlsnode keeps the certs it started with
# (harness-down removes tls/, so a fresh harness always gets new ones).
$tlsFiles = "ca.pem", "cert.pem", "key.pem", "server-cert.pem", "server-key.pem"
if (@($tlsFiles | Where-Object { -not (Test-Path -LiteralPath (Join-Path $TlsDir $_)) }).Count -gt 0) {
    New-HarnessTls -Dir $TlsDir
} else {
    Write-Host "Reusing TLS material in $TlsDir."
}

# ---------------------------------------------------------------------------
# Terraform CLI for terraform-plugin-testing (one download, cached in .bin).
function Install-HarnessTerraform {
    param([string]$Version, [string]$Dir)
    $os = if ($IsWindows) { 'windows' } elseif ($IsMacOS) { 'darwin' } else { 'linux' }
    $arch = switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture) {
        'Arm64' { 'arm64' } default { 'amd64' }
    }
    $exe = if ($IsWindows) { 'terraform.exe' } else { 'terraform' }
    $target = Join-Path $Dir "terraform_$Version"
    $bin = Join-Path $target $exe
    if (Test-Path -LiteralPath $bin) { return $bin }
    $zipName = "terraform_${Version}_${os}_${arch}.zip"
    $base = "https://releases.hashicorp.com/terraform/$Version"
    New-Item -ItemType Directory -Path $target -Force | Out-Null
    $zip = Join-Path $target $zipName
    Write-Host "Downloading $base/$zipName ..."
    Invoke-WebRequest -Uri "$base/$zipName" -OutFile $zip -UseBasicParsing
    $sums = (Invoke-WebRequest -Uri "$base/terraform_${Version}_SHA256SUMS" -UseBasicParsing).Content
    if ($sums -is [byte[]]) { $sums = [System.Text.Encoding]::ASCII.GetString($sums) }
    $want = ($sums -split "`n" | Where-Object { $_ -match "\s$([regex]::Escape($zipName))\s*$" } | Select-Object -First 1) -replace '\s.*$', ''
    $got = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLowerInvariant()
    if (-not $want -or $got -ne $want.ToLowerInvariant()) {
        Remove-Item -LiteralPath $target -Recurse -Force -ErrorAction SilentlyContinue
        throw "SHA256 mismatch for $zipName (got $got, want $want)"
    }
    Expand-Archive -LiteralPath $zip -DestinationPath $target -Force
    Remove-Item -LiteralPath $zip -Force
    return $bin
}

# docker compose CLI for TestAccComposeParity: the release reference/SOURCES.md pins (the docker/compose row), never
# whatever compose ships with Docker Desktop. One download into .bin, SHA256-checked against the release's checksums.txt.
# The standalone binary takes compose's arguments directly (no `compose` subcommand); the parity test knows both forms.
function Get-PinnedComposeVersion {
    if ($env:HARNESS_COMPOSE_VERSION) { return $env:HARNESS_COMPOSE_VERSION }
    $src = Get-Content -Raw -LiteralPath (Join-Path $RepoRoot 'reference/SOURCES.md')
    if ($src -match 'github\.com/docker/compose/tree/(v\d+\.\d+\.\d+)/') { return $Matches[1] }
    throw 'no docker/compose pin (github.com/docker/compose/tree/vX.Y.Z/) in reference/SOURCES.md'
}

function Install-HarnessCompose {
    param([string]$Version, [string]$Dir)
    $os = if ($IsWindows) { 'windows' } elseif ($IsMacOS) { 'darwin' } else { 'linux' }
    $arch = switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture) {
        'Arm64' { 'aarch64' } default { 'x86_64' }
    }
    $asset = "docker-compose-$os-$arch" + $(if ($IsWindows) { '.exe' } else { '' })
    $target = Join-Path $Dir "compose_$Version"
    $bin = Join-Path $target $asset
    if (Test-Path -LiteralPath $bin) { return $bin }
    $base = "https://github.com/docker/compose/releases/download/$Version"
    New-Item -ItemType Directory -Path $target -Force | Out-Null
    Write-Host "Downloading $base/$asset ..."
    Invoke-WebRequest -Uri "$base/$asset" -OutFile $bin -UseBasicParsing
    $sums = (Invoke-WebRequest -Uri "$base/checksums.txt" -UseBasicParsing).Content
    if ($sums -is [byte[]]) { $sums = [System.Text.Encoding]::ASCII.GetString($sums) }
    $want = ($sums -split "`n" | Where-Object { $_ -match "\s\*?$([regex]::Escape($asset))\s*$" } | Select-Object -First 1) -replace '\s.*$', ''
    $got = (Get-FileHash -LiteralPath $bin -Algorithm SHA256).Hash.ToLowerInvariant()
    if (-not $want -or $got -ne $want.ToLowerInvariant()) {
        Remove-Item -LiteralPath $target -Recurse -Force -ErrorAction SilentlyContinue
        throw "SHA256 mismatch for $asset (got $got, want $want)"
    }
    if (-not $IsWindows) { & chmod +x $bin }
    return $bin
}

$HarnessEnv['TF_ACC_COMPOSE_CLI'] = ''
try {
    $composeVersion = Get-PinnedComposeVersion
    $composeBin = Install-HarnessCompose -Version $composeVersion -Dir $BinDir
    $HarnessEnv['TF_ACC_COMPOSE_CLI'] = ConvertTo-SlashPath $composeBin
    Write-Host "docker compose $composeVersion at $composeBin"
} catch {
    Write-Warning "harness-up: could not install the pinned docker compose ($($_.Exception.Message)); TF_ACC_COMPOSE_CLI is empty and TestAccComposeParity skips."
}

try {
    $tf = Install-HarnessTerraform -Version $TerraformVersion -Dir $BinDir
    $HarnessEnv['TF_ACC_TERRAFORM_PATH'] = ConvertTo-SlashPath $tf
    Write-Host "Terraform $TerraformVersion at $tf"
} catch {
    Write-Warning "harness-up: could not install Terraform $TerraformVersion ($($_.Exception.Message)); exporting TF_ACC_TERRAFORM_VERSION only (terraform-plugin-testing installs it per test)."
}

# The Docker Hub pull-through cache keeps its data in an external volume so
# it survives harness-down (`compose down -v` leaves external volumes alone).
& docker volume inspect tfdocker-e2e-mirror-cache *> $null
if ($LASTEXITCODE -ne 0) {
    & docker volume create tfdocker-e2e-mirror-cache | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'harness-up: cannot create volume tfdocker-e2e-mirror-cache.' }
}

# The plain-HTTP registry (service plainregistry) must sit on a non-loopback address the host (the provider) and the
# dind daemons both reach, and every daemon lists it as an insecure registry (compose reads these two variables).
# It is an open, writable registry while the harness runs, so it is only ever bound to the address of a VIRTUAL adapter
# (WSL / Hyper-V "vEthernet", docker0, br-*, virbr*), which is not on the LAN, or to an address the user names:
#   HARNESS_PLAIN_HTTP_HOST_IP=<ipv4>  use this address (must belong to an interface of this machine; a warning when
#                                      that interface is not virtual, because the registry is then reachable from its network)
#   HARNESS_PLAIN_HTTP_HOST_IP=none    do not publish it off loopback (TestAccAuthRegistryImagePlainHTTPRemote skips)
# Unset: the address of the single virtual adapter, preferring one whose name contains "WSL". No virtual adapter, or
# several and none named WSL: harness-up stops with the list instead of guessing (never the LAN address). The address is
# read again on every run (a reboot moves the WSL adapter's address; harness-down + harness-up follows it).
function Get-HarnessLocalIPv4 {
    foreach ($ni in [System.Net.NetworkInformation.NetworkInterface]::GetAllNetworkInterfaces()) {
        if ($ni.OperationalStatus -ne 'Up' -or $ni.NetworkInterfaceType -eq 'Loopback') { continue }
        foreach ($ua in $ni.GetIPProperties().UnicastAddresses) {
            if ($ua.Address.AddressFamily -ne 'InterNetwork') { continue }
            $ip = $ua.Address.ToString()
            if ($ip -like '127.*' -or $ip -like '169.254.*') { continue }
            [pscustomobject]@{ Ip = $ip; Name = $ni.Name; Virtual = ($ni.Name -match '^(vEthernet|docker0|br-|virbr)') }
        }
    }
}
function Get-HarnessPlainHttpHostIp {
    $all = @(Get-HarnessLocalIPv4)
    $want = $env:HARNESS_PLAIN_HTTP_HOST_IP
    if ($want -eq 'none') { return $null }
    if ($want) {
        $hit = $all | Where-Object Ip -eq $want | Select-Object -First 1
        if (-not $hit) {
            throw "harness-up: HARNESS_PLAIN_HTTP_HOST_IP=$want is not an IPv4 address of an up interface on this machine (found: $((@($all | ForEach-Object { '{0} ({1})' -f $_.Ip, $_.Name }) -join ', ') ). Fix or unset it, or set it to 'none' to skip the plain-HTTP registry."
        }
        if (-not $hit.Virtual) {
            Write-Warning "harness-up: $want is on interface '$($hit.Name)', which is not a virtual adapter: the open, writable plain-HTTP registry on port 12385 is reachable from that network while the harness runs."
        }
        return $want
    }
    $virt = @($all | Where-Object Virtual)
    $wsl = @($virt | Where-Object { $_.Name -match 'WSL' })
    if ($wsl.Count -ge 1) { return $wsl[0].Ip }
    if ($virt.Count -eq 1) { return $virt[0].Ip }
    $listing = if ($all.Count) { (@($all | ForEach-Object { '{0} ({1})' -f $_.Ip, $_.Name }) -join ', ') } else { 'none' }
    if ($virt.Count -eq 0) {
        throw "harness-up: no virtual network adapter (vEthernet*, docker0, br-*, virbr*) with an IPv4 address is up, and the plain-HTTP registry must not be published on a LAN address by guesswork. Up addresses: $listing. Set HARNESS_PLAIN_HTTP_HOST_IP=<address> to choose one, or HARNESS_PLAIN_HTTP_HOST_IP=none to run without it."
    }
    throw "harness-up: $($virt.Count) virtual adapters are up and none is named WSL: $((@($virt | ForEach-Object { '{0} ({1})' -f $_.Ip, $_.Name }) -join ', ')). Set HARNESS_PLAIN_HTTP_HOST_IP=<address> to choose one, or 'none' to run without the plain-HTTP registry."
}
$plainIp = Get-HarnessPlainHttpHostIp
if ($plainIp) {
    $env:HARNESS_PLAIN_HTTP_HOST_IP = $plainIp
    $env:HARNESS_PLAIN_HTTP_ADDR = "${plainIp}:12385"
    $HarnessEnv['TF_ACC_PLAIN_HTTP_REGISTRY'] = $env:HARNESS_PLAIN_HTTP_ADDR
    Write-Host "plainregistry: plain-HTTP registry published on non-loopback address $($env:HARNESS_PLAIN_HTTP_ADDR)."
} else {
    $env:HARNESS_PLAIN_HTTP_HOST_IP = ''
    $env:HARNESS_PLAIN_HTTP_ADDR = ''
    Write-Warning 'harness-up: HARNESS_PLAIN_HTTP_HOST_IP=none: the plain-HTTP registry stays on 127.0.0.1 and TestAccAuthRegistryImagePlainHTTPRemote skips.'
}

# Engine matrix: HARNESS_DIND_TAG picks another docker:<tag> for every dind node (the pinned default in
# docker-compose.yml stays untouched when it is unset). A '-rootless' tag also needs /run writable by uid 1000.
if ($env:HARNESS_DIND_TAG) {
    $env:HARNESS_DIND_IMAGE = "docker:$($env:HARNESS_DIND_TAG)"
    $env:HARNESS_DIND_RUN_TMPFS = if ($env:HARNESS_DIND_TAG -match 'rootless') { '/run:uid=1000,gid=1000,mode=1777' } else { '/run' }
    # Engines before 27 reject --feature (and have no containerd image store to switch): overlay2 stays, the flag goes.
    $dindMajor = if ($env:HARNESS_DIND_TAG -match '^(\d+)\.') { [int]$Matches[1] } else { 99 }
    $env:HARNESS_DIND_EXTRA = if ($env:HARNESS_DIND_TAG -match 'rootless') { '--default-address-pool=base=10.222.0.0/16,size=24' } else { '' }
    $env:HARNESS_DIND_FEATURE_OFF = if ($dindMajor -lt 27) { '--storage-driver=overlay2' } else { '' }
    $env:HARNESS_DIND_FEATURE_ON = $env:HARNESS_DIND_FEATURE_OFF
    Write-Host "harness-up: dind nodes run $($env:HARNESS_DIND_IMAGE) (HARNESS_DIND_TAG)."
} else {
    $env:HARNESS_DIND_IMAGE = ''
    $env:HARNESS_DIND_RUN_TMPFS = ''
    $env:HARNESS_DIND_FEATURE_OFF = ''
    $env:HARNESS_DIND_FEATURE_ON = ''
    $env:HARNESS_DIND_EXTRA = ''
}

# Opt-in Podman node (compose profile `podman`): HARNESS_PODMAN=1 or Invoke-E2E -Podman. Off by default.
$PodmanOn = $env:HARNESS_PODMAN -eq '1'
$ProfileArgs = if ($PodmanOn) { @('--profile', 'podman') } else { @() }
& docker compose -f $ComposeFile @ProfileArgs up -d --wait
if ($LASTEXITCODE -ne 0) {
    throw "harness-up: 'docker compose up -d --wait' failed (exit $LASTEXITCODE)."
}

# --wait relies on the healthchecks; additionally confirm each published
# endpoint answers from the host side (port publishing can lag).
function Wait-HarnessDaemon {
    param([string]$Name, [string[]]$DockerArgs)
    for ($i = 1; $i -le 60; $i++) {
        & docker @DockerArgs info *> $null
        if ($LASTEXITCODE -eq 0) {
            Write-Host "$Name ready at $($DockerArgs[1])"
            return
        }
        Start-Sleep -Seconds 2
    }
    & docker compose -f $ComposeFile logs --tail=50 $Name 2>&1 | Write-Host
    throw "harness-up: $Name did not answer at $($DockerArgs[1]) within 120s"
}
function Wait-HarnessHttp {
    param([string]$Name, [string]$Url, [int]$ExpectStatus = 200)
    for ($i = 1; $i -le 60; $i++) {
        try {
            $status = (Invoke-WebRequest -Uri $Url -UseBasicParsing -TimeoutSec 5 -SkipHttpErrorCheck).StatusCode
            if ($status -eq $ExpectStatus) {
                Write-Host "$Name ready at $Url"
                return
            }
        } catch {
            Write-Verbose "harness-up: ${Name}: $($_.Exception.Message)"
        }
        Start-Sleep -Seconds 2
    }
    & docker compose -f $ComposeFile logs --tail=50 $Name 2>&1 | Write-Host
    throw "harness-up: $Name did not answer at $Url within 120s"
}

Wait-HarnessDaemon -Name manager -DockerArgs @('-H', $HarnessEnv.DOCKER_HOST)
Wait-HarnessDaemon -Name worker1 -DockerArgs @('-H', $HarnessEnv.DOCKER_WORKER1_HOST)
Wait-HarnessDaemon -Name worker2 -DockerArgs @('-H', $HarnessEnv.DOCKER_WORKER2_HOST)
Wait-HarnessDaemon -Name worker3 -DockerArgs @('-H', $HarnessEnv.DOCKER_WORKER3_HOST)
Wait-HarnessDaemon -Name worker4 -DockerArgs @('-H', $HarnessEnv.DOCKER_WORKER4_HOST)
Wait-HarnessDaemon -Name cdnode -DockerArgs @('-H', $HarnessEnv.TF_ACC_CONTAINERD_HOST)
Wait-HarnessDaemon -Name tlsnode -DockerArgs @('-H', $HarnessEnv.TF_ACC_TLS_HOST, '--tlsverify',
    '--tlscacert', $HarnessEnv.TF_ACC_TLS_CA, '--tlscert', $HarnessEnv.TF_ACC_TLS_CERT, '--tlskey', $HarnessEnv.TF_ACC_TLS_KEY)
Wait-HarnessHttp -Name registry -Url "http://$($HarnessEnv.TF_ACC_REGISTRY)/v2/"
# authregistry answers 401 (login required) on /v2/ until the request carries credentials.
Wait-HarnessHttp -Name authregistry -Url "http://$($HarnessEnv.TF_ACC_AUTH_REGISTRY)/v2/" -ExpectStatus 401
if ($HarnessEnv.Contains('TF_ACC_PLAIN_HTTP_REGISTRY')) {
    Wait-HarnessHttp -Name plainregistry -Url "http://$($HarnessEnv.TF_ACC_PLAIN_HTTP_REGISTRY)/v2/"
} else {
    Wait-HarnessHttp -Name plainregistry -Url 'http://127.0.0.1:12385/v2/'
}
# buildkit (mutual TLS) and proxy: accepting TCP is the check here; their tests do the real handshake.
function Wait-HarnessTcp {
    param([string]$Name, [string]$HostName, [int]$Port)
    for ($i = 1; $i -le 60; $i++) {
        $c = [System.Net.Sockets.TcpClient]::new()
        try {
            $c.ConnectAsync($HostName, $Port).Wait(3000) | Out-Null
            if ($c.Connected) { Write-Host "$Name ready at ${HostName}:$Port"; return }
        } catch { Write-Verbose "harness-up: ${Name}: $($_.Exception.Message)" } finally { $c.Dispose() }
        Start-Sleep -Seconds 2
    }
    & docker compose -f $ComposeFile logs --tail=50 $Name 2>&1 | Write-Host
    throw "harness-up: $Name did not accept TCP at ${HostName}:$Port within 120s"
}
Wait-HarnessTcp -Name buildkit -HostName 127.0.0.1 -Port 12386
Wait-HarnessTcp -Name proxy -HostName 127.0.0.1 -Port 12387
if ($PodmanOn) {
    # The Docker-compatible API of the Podman node: /_ping, then its version and API version.
    $podmanHost = 'tcp://127.0.0.1:12388'
    Wait-HarnessHttp -Name podman -Url 'http://127.0.0.1:12388/_ping'
    $pv = Invoke-RestMethod -Uri 'http://127.0.0.1:12388/version' -TimeoutSec 15
    Write-Host "podman: Version $($pv.Version) API $($pv.ApiVersion)"
    $HarnessEnv['TF_ACC_PODMAN_HOST'] = $podmanHost
    # The rootless service of the same node (user `podman`, uid 1000), 127.0.0.1:12389.
    Wait-HarnessHttp -Name podman-rootless -Url 'http://127.0.0.1:12389/_ping'
    $HarnessEnv['TF_ACC_PODMAN_ROOTLESS_HOST'] = 'tcp://127.0.0.1:12389'
}

# Stale swarm state: a harness that never reached harness-down keeps its manager-data / worker volumes, and the daemon
# comes back inside the old swarm. The plain pass and `docker swarm init` (the -SwarmInit pass) both need nodes outside
# any swarm, so leave it here, once, and say so in one line.
$staleSwarm = [System.Collections.Generic.List[string]]::new()
foreach ($n in @(@{ Name = 'manager'; Host = $HarnessEnv.DOCKER_HOST }, @{ Name = 'worker1'; Host = $HarnessEnv.DOCKER_WORKER1_HOST },
        @{ Name = 'worker2'; Host = $HarnessEnv.DOCKER_WORKER2_HOST }, @{ Name = 'worker3'; Host = $HarnessEnv.DOCKER_WORKER3_HOST },
        @{ Name = 'worker4'; Host = $HarnessEnv.DOCKER_WORKER4_HOST })) {
    $swarmState = (& docker -H $n.Host info --format '{{.Swarm.LocalNodeState}}' 2>&1 | Out-String).Trim()
    if ($LASTEXITCODE -eq 0 -and $swarmState -and $swarmState -ne 'inactive') {
        $leave = (& docker -H $n.Host swarm leave --force 2>&1 | Out-String).Trim()
        if ($LASTEXITCODE -ne 0) { throw "harness-up: $($n.Name) is in a stale swarm (state $swarmState) and could not leave it: $leave" }
        $staleSwarm.Add($n.Name)
    }
}
if ($staleSwarm.Count) { Write-Host "harness-up: reset stale swarm state (a leftover volume kept $($staleSwarm -join ', ') in a swarm): left the swarm on each." }

# Engine version, API version and image store of the swarm manager and of
# cdnode, from the daemons themselves. TF_ACC_CONTAINERD_HOST is exported
# only when cdnode really runs the containerd image store; the overlay2
# nodes must not (they opt out of the Engine 29 default in docker-compose.yml).
foreach ($n in @(@{ Name = 'manager'; Host = $HarnessEnv.DOCKER_HOST }, @{ Name = 'cdnode'; Host = $HarnessEnv.TF_ACC_CONTAINERD_HOST })) {
    $ver = (& docker -H $n.Host version --format '{{.Server.Version}} API {{.Server.APIVersion}}' 2>&1 | Out-String).Trim()
    $store = (& docker -H $n.Host info --format '{{.Driver}} {{range .DriverStatus}}{{index . 0}}={{index . 1}} {{end}}' 2>&1 | Out-String).Trim()
    Write-Host "$($n.Name): Engine $ver, storage $store"
    if ($n.Name -eq 'manager' -and $store -match 'io\.containerd\.snapshotter') {
        Write-Warning 'harness-up: the manager runs the containerd image store; the overlay2 graph-driver coverage is gone (check docker-compose.yml).'
    }
    if ($n.Name -eq 'cdnode' -and $store -notmatch 'io\.containerd\.snapshotter') {
        Write-Warning 'harness-up: cdnode does not run the containerd image store; not exporting TF_ACC_CONTAINERD_HOST (the containerd tests skip).'
        $HarnessEnv.Remove('TF_ACC_CONTAINERD_HOST')
    }
}
# The self-signed TLS registry: best effort, only its one test needs it.
$tlsRegistryUp = $false
for ($i = 1; $i -le 30 -and -not $tlsRegistryUp; $i++) {
    try {
        $tlsRegistryUp = (Invoke-WebRequest -Uri "https://$($HarnessEnv.TF_ACC_TLS_REGISTRY)/v2/" -UseBasicParsing -SkipCertificateCheck -TimeoutSec 5).StatusCode -eq 200
    } catch {
        Start-Sleep -Seconds 2
    }
}
if ($tlsRegistryUp) {
    Write-Host "tlsregistry ready at https://$($HarnessEnv.TF_ACC_TLS_REGISTRY)/v2/"
} else {
    Write-Warning 'harness-up: tlsregistry did not answer over HTTPS; TestAccRegistryImageDataInsecureSkipVerify will skip.'
    $HarnessEnv.Remove('TF_ACC_TLS_REGISTRY')
}

# ---------------------------------------------------------------------------
# Docker CLI against the harness manager; returns @{ Exit; Out }.
# A simple function ($args, no param block) so --flags pass through as-is.
function Invoke-Manager {
    $out = & docker -H $HarnessEnv.DOCKER_HOST @args 2>&1
    return @{ Exit = $LASTEXITCODE; Out = (($out | ForEach-Object { "$_" }) -join "`n").Trim() }
}

# Seed the harness registry with the Docker Hub images the tests use.
$seeded = [System.Collections.Generic.List[string]]::new()
$seedRefs = @(Get-Content -LiteralPath $SeedFile | ForEach-Object { $_.Trim() } | Where-Object { $_ -and -not $_.StartsWith('#') })
foreach ($ref in $seedRefs) {
    $copy = "$($HarnessEnv.TF_ACC_REGISTRY_NODES)/$ref"
    $r = Invoke-Manager pull --quiet $ref
    if ($r.Exit -eq 0) { $r = Invoke-Manager tag $ref $copy }
    if ($r.Exit -eq 0) { $r = Invoke-Manager push --quiet $copy }
    # Leave the manager's image store as empty as compose up made it.
    $null = Invoke-Manager rmi $copy $ref
    if ($r.Exit -eq 0) {
        $seeded.Add($ref)
    } else {
        Write-Warning "harness-up: could not seed $ref into the harness registry; the tests keep pulling it from Docker Hub. $($r.Out)"
    }
}
$HarnessEnv['TF_ACC_SEEDED_IMAGES'] = $seeded -join ','
# cdnode must reach the harness registry under the name the provider uses (127.0.0.1:12380), through the
# cdnode-registry-bridge sidecar; probe it with a real pull of a seeded image (best effort, warns).
if ($seeded.Count -gt 0 -and $HarnessEnv.Contains('TF_ACC_CONTAINERD_HOST')) {
    $probe = "$($HarnessEnv.TF_ACC_REGISTRY)/$($seeded[0])"
    $out = & docker -H $HarnessEnv.TF_ACC_CONTAINERD_HOST pull --quiet $probe 2>&1 | Out-String
    if ($LASTEXITCODE -eq 0) {
        Write-Host "cdnode reaches the harness registry as $($HarnessEnv.TF_ACC_REGISTRY) (pulled $probe)."
        $null = & docker -H $HarnessEnv.TF_ACC_CONTAINERD_HOST rmi $probe 2>&1
    } else {
        Write-Warning "harness-up: cdnode cannot pull $probe; the tests that push from cdnode to $($HarnessEnv.TF_ACC_REGISTRY) will fail. $out"
    }
}
Write-Host "Seeded $($seeded.Count)/$($seedRefs.Count) images into the harness registry as $($HarnessEnv.TF_ACC_REGISTRY_NODES)/<ref>."

# tfacc plugin fixtures: one static linux binary, two plugin directories
# (config.json + rootfs/). The docker CLI uploads the directory (and marks
# files executable when it runs on Windows), so plugin create works against
# the remote manager.
function Build-HarnessPlugins {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) { throw 'go is not on PATH' }
    $r = Invoke-Manager info --format '{{.Architecture}}'
    if ($r.Exit -ne 0) { throw "manager architecture: $($r.Out)" }
    $goarch = if ($r.Out -in 'aarch64', 'arm64') { 'arm64' } else { 'amd64' }
    Remove-Item -LiteralPath $PluginsDir -Recurse -Force -ErrorAction SilentlyContinue
    New-Item -ItemType Directory -Path $PluginsDir -Force | Out-Null
    $bin = Join-Path $PluginsDir 'tfaccplugin'
    $saved = @{ GOOS = $env:GOOS; GOARCH = $env:GOARCH; CGO_ENABLED = $env:CGO_ENABLED }
    $env:GOOS = 'linux'; $env:GOARCH = $goarch; $env:CGO_ENABLED = '0'
    Push-Location $RepoRoot
    try {
        $out = & go build -trimpath -o $bin ./test/harness/tfaccplugin 2>&1
        if ($LASTEXITCODE -ne 0) { throw "go build ./test/harness/tfaccplugin: $($out | Out-String)" }
    } finally {
        Pop-Location
        foreach ($k in $saved.Keys) {
            if ($null -eq $saved[$k]) { Remove-Item "Env:$k" -ErrorAction SilentlyContinue } else { Set-Item "Env:$k" $saved[$k] }
        }
    }
    foreach ($kind in 'volume', 'csi') {
        $dir = Join-Path $PluginsDir $kind
        $rootfs = Join-Path $dir 'rootfs'
        foreach ($d in 'run/docker/plugins', 'dev', 'proc', 'sys', 'tmp', 'etc') {
            New-Item -ItemType Directory -Path (Join-Path $rootfs $d) -Force | Out-Null
        }
        Copy-Item -LiteralPath $bin -Destination (Join-Path $rootfs 'tfaccplugin')
        Copy-Item -LiteralPath (Join-Path $HarnessDir "tfaccplugin/$kind/config.json") -Destination (Join-Path $dir 'config.json')
    }
    Remove-Item -LiteralPath $bin -Force
}
try {
    Build-HarnessPlugins
    $HarnessEnv['TF_ACC_PLUGIN_DIR'] = ConvertTo-SlashPath (Join-Path $PluginsDir 'volume')
    $HarnessEnv['TF_ACC_CSI_PLUGIN_DIR'] = ConvertTo-SlashPath (Join-Path $PluginsDir 'csi')
    $HarnessEnv['TF_ACC_CSI_PLUGIN'] = 'tfacc-csi'
    $pluginRef = "$($HarnessEnv.TF_ACC_REGISTRY)/tfacc/noop-volume:1"
    $r = Invoke-Manager plugin create $pluginRef (Join-Path $PluginsDir 'volume')
    if ($r.Exit -eq 0) { $r = Invoke-Manager plugin push $pluginRef }
    $null = Invoke-Manager plugin rm --force $pluginRef
    if ($r.Exit -eq 0) {
        $HarnessEnv['TF_ACC_PLUGIN'] = $pluginRef
        Write-Host "tfacc plugins built in $PluginsDir; volume plugin pushed as $pluginRef."
    } else {
        Write-Warning "harness-up: could not push the tfacc volume plugin: $($r.Out)"
    }
} catch {
    Write-Warning "harness-up: tfacc plugin fixtures not built ($($_.Exception.Message)); the plugin tests will skip."
}

# Docker Hub search goes from the daemon straight to index.docker.io (no
# mirror, no credentials): probe it the way docker_image_search does.
$r = Invoke-Manager search --limit 1 --format '{{.Name}}' busybox
if ($r.Exit -eq 0 -and $r.Out) {
    $HarnessEnv['TPD_ACC_INTERNET'] = '1'
} else {
    $HarnessEnv['TF_ACC_SKIP_INTERNET'] = '1'
    Write-Warning "harness-up: the manager cannot reach Docker Hub search; exporting TF_ACC_SKIP_INTERNET=1 (the Internet tests skip). $($r.Out)"
}

# LF line endings and no BOM so bash `source` reads it cleanly; values are
# double-quoted (paths may contain spaces).
$lines = foreach ($k in $HarnessEnv.Keys) { "export $k=`"$($HarnessEnv[$k])`"" }
[System.IO.File]::WriteAllText($EnvFile, (($lines -join "`n") + "`n"), [System.Text.UTF8Encoding]::new($false))

foreach ($k in $HarnessEnv.Keys) {
    Set-Item -Path "Env:$k" -Value $HarnessEnv[$k]
}

Write-Host "Wrote ${EnvFile}:"
Get-Content $EnvFile | Write-Host
Write-Host 'Harness variables are also set in this PowerShell session.'
