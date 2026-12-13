# Test of examples/guides/agent-on-podman on the harness Podman node: Invoke-Build PodmanAgentTest (rootful service) or
# PodmanAgentTestRootless (the node's rootless service). Not named *.tests.ps1 on purpose: ExampleTests runs those on the dind manager, and this
# guide is meant for Podman. Module: test/TfDockerTest. One apply, eight named checks (a to h), one destroy.
# Results, one line per check (status pass | fail | unverified | blocked): $env:PODMAN_AGENT_RESULTS, default
# test/harness/.logs/podman-agent/agent-stack.<rootful|rootless>.results.txt. No API key, login or token is used or needed anywhere.
BeforeDiscovery { Import-Module (Join-Path $PSScriptRoot '../../../test/TfDockerTest') -Force }

BeforeAll {
    Import-Module (Join-Path $PSScriptRoot '../../../test/TfDockerTest') -Force
    $script:Repo = (Resolve-Path (Join-Path $PSScriptRoot '../../..')).Path
    $script:Mode = if ($env:PODMAN_AGENT_MODE) { $env:PODMAN_AGENT_MODE } else { 'rootful' }
    $script:ResultsFile = if ($env:PODMAN_AGENT_RESULTS) { $env:PODMAN_AGENT_RESULTS } else { Join-Path $script:Repo "test/harness/.logs/podman-agent/agent-stack.$script:Mode.results.txt" }
    $null = New-Item -ItemType Directory -Force (Split-Path -Parent $script:ResultsFile)
    Set-Content -LiteralPath $script:ResultsFile -Value "# agent-on-podman ($script:Mode) $(Get-Date -Format o) DOCKER_HOST=$env:DOCKER_HOST"

    function Write-Check([string]$Id, [string]$Status, [string]$Note) {
        Add-Content -LiteralPath $script:ResultsFile -Value "check=$Id status=$Status mode=$script:Mode note=$(($Note -replace '\s+', ' ').Trim())"
    }
    # docker exec through the host's docker CLI (test tooling, not the provider) against DOCKER_HOST.
    function Invoke-InContainer([string]$Name, [string[]]$Cmd, [string]$WorkDir) {
        $a = @('exec'); if ($WorkDir) { $a += @('-w', $WorkDir) }
        $out = & docker @a $Name @Cmd 2>&1 | ForEach-Object { "$_" }
        [pscustomobject]@{ Exit = $LASTEXITCODE; Output = ($out -join "`n").Trim() }
    }
    function Get-Inspect([string]$Kind, [string]$Name) {
        $j = & docker $Kind inspect $Name 2>$null
        if ($LASTEXITCODE) { return $null }
        ($j -join "`n" | ConvertFrom-Json -Depth 50)[0]
    }
    function Get-ImageRefs { @((& docker image ls --all --no-trunc --format '{{.ID}} {{.Repository}}:{{.Tag}}') | ForEach-Object { "$_" }) }
    [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
    $script:Fail = $null

    if ($env:TPD_EXAMPLE_ALLOW_HOST -ne '1') { throw 'run through Invoke-Build PodmanAgentTest (TPD_EXAMPLE_ALLOW_HOST=1 is set there for the Podman endpoints)' }
    $script:Root = Join-Path $script:Repo ('test/harness/.work/podman-agent-' + [IO.Path]::GetRandomFileName().Replace('.', ''))
    $script:Work = Join-Path $script:Root 'work'
    $null = New-Item -ItemType Directory -Force $script:Work
    $script:Log = Join-Path $script:Repo "test/harness/.logs/podman-agent/agent-stack-$script:Mode.terraform.log"
    Set-Content -LiteralPath $script:Log -Value "# $(Get-Date -Format o)"
    # Same files as the example folder; the test files and any .terraform are left out.
    Get-ChildItem -LiteralPath $PSScriptRoot -Force | Where-Object { $_.Name -notlike '*test*.ps1' -and $_.Name -notin '.terraform', '.terraform.lock.hcl', 'terraform.tfstate', 'terraform.tfstate.backup' } |
        ForEach-Object { Copy-Item -LiteralPath $_.FullName -Destination $script:Work -Recurse }

    $mirror = Initialize-TfProviderMirror
    $script:Saved = @{}
    foreach ($n in 'TF_CLI_CONFIG_FILE', 'TF_IN_AUTOMATION', 'TF_INPUT', 'CHECKPOINT_DISABLE') { $script:Saved[$n] = [Environment]::GetEnvironmentVariable($n) }
    $env:TF_CLI_CONFIG_FILE = New-TfMirrorConfig -ProvidersDir $mirror.Providers -Path (Join-Path $script:Root 'mirror.tfrc')
    $env:TF_IN_AUTOMATION = '1'; $env:TF_INPUT = '0'; $env:CHECKPOINT_DISABLE = '1'
    # The image builds (Debian packages, the CLI installer) take a while; the module's per-call deadline is a whole-test one.
    & (Get-Module TfDockerTest) { $script:TfDeadline = (Get-Date).AddMinutes(30) }

    $script:Baseline = [pscustomobject]@{
        Containers = @((& docker ps -a -q --no-trunc) | ForEach-Object { "$_" })
        Networks   = @((& docker network ls -q --no-trunc) | ForEach-Object { "$_" })
        Volumes    = @((& docker volume ls -q) | ForEach-Object { "$_" })
        Images     = Get-ImageRefs
    }
    $script:Tf = {
        param([string[]]$TfArgs, [int[]]$Ok = @(0))
        $r = if ($TfArgs[0] -eq 'init') { Invoke-TfInit -WorkingDir $script:Work -Arguments $TfArgs -LogFile $script:Log } else { Invoke-TfCli -WorkingDir $script:Work -Arguments $TfArgs -LogFile $script:Log }
        if ($r.ExitCode -notin $Ok) { throw "terraform $($TfArgs -join ' ') failed (exit $($r.ExitCode)): $(($r.Output | Select-Object -Last 25) -join ' | ')" }
        Assert-NoContractDrop -Output $r.Output -Label ($TfArgs -join ' ')
        $r
    }
    $script:Applied = $false
    $script:Destroyed = $false
    try {
        $null = & $script:Tf @('init', '-input=false', '-no-color')
        $script:Applied = $true
        $null = & $script:Tf @('apply', '-auto-approve', '-input=false', '-no-color')
        $o = & $script:Tf @('output', '-json')
        $script:Out = ($o.Output -join "`n") | ConvertFrom-Json -Depth 20
    } catch {
        $script:Fail = $_.Exception.Message
        Write-Check 'apply' 'fail' $script:Fail
    }
}

AfterAll {
    if ($script:Applied -and -not $script:Destroyed) {
        try { $null = & $script:Tf @('destroy', '-auto-approve', '-input=false', '-no-color') } catch { Write-Warning "AfterAll destroy: $($_.Exception.Message)" }
    }
    # Whatever a failed run left behind (new objects since the baseline) is removed, so the node stays clean.
    try {
        foreach ($c in (& docker ps -a -q --no-trunc) | Where-Object { $_ -notin $script:Baseline.Containers }) { & docker rm -f $c *> $null }
        foreach ($n in (& docker network ls -q --no-trunc) | Where-Object { $_ -notin $script:Baseline.Networks }) { & docker network rm $n *> $null }
        foreach ($v in (& docker volume ls -q) | Where-Object { $_ -notin $script:Baseline.Volumes }) { & docker volume rm -f $v *> $null }
    } catch {}
    foreach ($n in $script:Saved.Keys) { [Environment]::SetEnvironmentVariable($n, $script:Saved[$n]) }
    & (Get-Module TfDockerTest) { $script:TfDeadline = $null }
    Remove-Item -LiteralPath $script:Root -Recurse -Force -ErrorAction Ignore
}

Describe 'examples/guides/agent-on-podman' -Tag 'podman', 'guide' {
    BeforeEach {
        if ($script:Fail) { throw "the apply failed, nothing to check: $script:Fail" }
        $script:C = $script:Out.container_names.value
        $script:N = $script:Out.network_names.value
        $script:I = $script:Out.image_names.value
    }

    It 'a. all three images build and all three containers reach running' {
        try {
            foreach ($k in 'agent', 'router', 'mcp_server') {
                $img = Get-Inspect image $script:I.$k
                $img | Should -Not -BeNullOrEmpty -Because "image $($script:I.$k) is built on the node"
                $ctr = Get-Inspect container $script:C.$k
                $ctr.State.Running | Should -BeTrue -Because "container $($script:C.$k) is running (state $($ctr.State.Status))"
            }
            Write-Check 'a' 'pass' "images $($script:I.agent), $($script:I.router), $($script:I.mcp_server) built; containers running"
        } catch { Write-Check 'a' 'fail' $_.Exception.Message; throw }
    }

    It 'b. the CLI version command exits 0 inside the agent container' {
        try {
            $r = Invoke-InContainer $script:C.agent @('claude', '--version')
            $r.Exit | Should -Be 0 -Because $r.Output
            Write-Check 'b' 'pass' "claude --version -> $($r.Output)"
        } catch { Write-Check 'b' 'fail' $_.Exception.Message; throw }
    }

    It 'c. each uploaded file exists at its path, is owned by the non-root user and matches its output hash' {
        try {
            $notes = @()
            foreach ($k in $script:Out.config_paths.value.PSObject.Properties.Name) {
                $path = $script:Out.config_paths.value.$k
                $want = $script:Out.config_sha256.value.$k
                $st = Invoke-InContainer $script:C.agent @('stat', '-c', '%U %u %g', $path)
                $st.Exit | Should -Be 0 -Because "$path exists ($($st.Output))"
                $st.Output | Should -Match '^agent 10001 10001$' -Because "$path is owned by the agent user"
                $h = Invoke-InContainer $script:C.agent @('sha256sum', $path)
                ($h.Output -split '\s+')[0] | Should -Be $want -Because "$path matches the config_sha256.$k output"
                $notes += "$k=$path"
            }
            Write-Check 'c' 'pass' ($notes -join ' ')
        } catch { Write-Check 'c' 'fail' $_.Exception.Message; throw }
    }

    It 'd. initialize and tools/list sent to the router from the agent container return the test tool' {
        try {
            $url = 'http://router:8080/mcp'
            $post = { param($body) Invoke-InContainer $script:C.agent @('curl', '-sS', '-m', '10', '-X', 'POST', $url, '-H', 'Content-Type: application/json', '-H', 'Accept: application/json, text/event-stream', '-d', $body) }
            $i = & $post '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"agent-on-podman-test","version":"1"}}}'
            $i.Exit | Should -Be 0 -Because $i.Output
            $ij = $i.Output | ConvertFrom-Json
            $ij.result.serverInfo.name | Should -Be 'agent-on-podman-mcp'
            $l = & $post '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
            $l.Exit | Should -Be 0 -Because $l.Output
            $names = @(($l.Output | ConvertFrom-Json).result.tools | ForEach-Object { $_.name })
            $names | Should -Contain 'echo'
            Write-Check 'd' 'pass' "initialize -> $($ij.result.serverInfo.name) $($ij.result.protocolVersion); tools/list -> $($names -join ',')"
        } catch { Write-Check 'd' 'fail' $_.Exception.Message; throw }
    }

    It 'e. from the agent container the MCP server is not reachable directly and an outside address is not reachable' {
        try {
            $ip = (Get-Inspect container $script:C.mcp_server).NetworkSettings.Networks.($script:N.tools_net).IPAddress
            $ip | Should -Not -BeNullOrEmpty
            # Control: the targets are alive. The router (same network) reaches the MCP server by name and by IP.
            foreach ($t in 'mcp-server', $ip) {
                $ctl = Invoke-InContainer $script:C.router @('wget', '-q', '-T', '5', '-O-', "http://${t}:8080/healthz")
                $ctl.Exit | Should -Be 0 -Because "control: the router reaches the MCP server at $t ($($ctl.Output))"
            }
            $tried = @()
            foreach ($t in @("http://mcp-server:8080/healthz", "http://$($script:C.mcp_server):8080/healthz", "http://${ip}:8080/healthz", 'https://1.1.1.1', 'https://registry.npmjs.org', 'http://8.8.8.8')) {
                $r = Invoke-InContainer $script:C.agent @('curl', '-sS', '-m', '6', '-o', '/dev/null', $t)
                $r.Exit | Should -Not -Be 0 -Because "the agent container must not reach $t"
                $tried += "$t exit=$($r.Exit)"
            }
            Write-Check 'e' 'pass' ($tried -join '; ')
        } catch { Write-Check 'e' 'fail' $_.Exception.Message; throw }
    }

    It 'f. the agent container has no credential-looking environment variables, no engine socket and runs as non-root' {
        try {
            $ctr = Get-Inspect container $script:C.agent
            $re = '(?i)(KEY|TOKEN|SECRET|PASSW|CREDENTIAL|AUTH|ANTHROPIC|COOKIE|SESSION)'
            $cfgEnv = @($ctr.Config.Env | ForEach-Object { ($_ -split '=', 2)[0] })
            $live = (Invoke-InContainer $script:C.agent @('env')).Output -split "`n" | ForEach-Object { ($_ -split '=', 2)[0] }
            @($cfgEnv + $live | Where-Object { $_ -match $re }) | Should -BeNullOrEmpty -Because 'no credential-looking variable names'
            $mounts = @($ctr.Mounts | ForEach-Object { "$($_.Source) $($_.Destination)" }) + @($ctr.HostConfig.Binds)
            @($mounts | Where-Object { $_ -match '(docker|podman)\.sock|containerd\.sock|/run/user' }) | Should -BeNullOrEmpty -Because 'no engine socket mounted'
            $sock = Invoke-InContainer $script:C.agent @('sh', '-c', 'for s in /var/run/docker.sock /run/docker.sock /run/podman/podman.sock /var/run/podman/podman.sock /run/containerd/containerd.sock; do test -e $s && echo "$s"; done; true')
            $sock.Output | Should -BeNullOrEmpty -Because 'no socket file exists in the container'
            $id = Invoke-InContainer $script:C.agent @('id', '-u')
            $id.Output | Should -Not -Be '0'
            $ctr.Config.User | Should -Be 'agent'
            $ctr.HostConfig.Privileged | Should -BeFalse
            Write-Check 'f' 'pass' "env names: $($cfgEnv -join ','); uid $($id.Output); user $($ctr.Config.User); mounts: $(@($mounts | Where-Object { $_ }).Count)"
        } catch { Write-Check 'f' 'fail' $_.Exception.Message; throw }
    }

    It 'g. a CLI subcommand that lists configured MCP servers runs without a login' {
        $list = Invoke-InContainer $script:C.agent @('claude', 'mcp', 'list') '/home/agent/workspace'
        $get = Invoke-InContainer $script:C.agent @('claude', 'mcp', 'get', 'tools') '/home/agent/workspace'
        Add-Content -LiteralPath $script:Log -Value @("### claude mcp list (exit $($list.Exit))", $list.Output, "### claude mcp get tools (exit $($get.Exit))", $get.Output)
        $text = "claude mcp list exit=$($list.Exit): $($list.Output) || claude mcp get tools exit=$($get.Exit): $($get.Output) || skills: the CLI documents no non-interactive command that lists skills (/skills is in-session), so only the file's presence is checked (c)"
        if ($list.Exit -eq 0 -and $list.Output -match 'tools' -and $list.Output -match 'router:8080') {
            Write-Check 'g' 'pass' $text
        } elseif ($list.Output -match '(?i)log ?in|authenticat|api key|sign in|credential|ANTHROPIC') {
            Write-Check 'g' 'unverified' "the CLI asks for a login: $text"
            Set-ItResult -Skipped -Because "the CLI asks for a login: $($list.Output)"
        } else {
            Write-Check 'g' 'fail' $text
            throw "claude mcp list did not report the configured server: $text"
        }
    }

    It 'h. a second plan is empty and destroy leaves no containers, networks, volumes or images of this configuration' {
        try {
            $p = & $script:Tf @('plan', '-detailed-exitcode', '-input=false', '-no-color') @(0, 2)
            $p.ExitCode | Should -Be 0 -Because "the second plan is empty: $(($p.Output | Select-Object -Last 15) -join ' | ')"
            $null = & $script:Tf @('destroy', '-auto-approve', '-input=false', '-no-color')
            $script:Destroyed = $true
            $names = @($script:C.PSObject.Properties.Value) + @($script:N.PSObject.Properties.Value)
            $left = @()
            foreach ($n in $script:C.PSObject.Properties.Value) { if (Get-Inspect container $n) { $left += "container $n" } }
            foreach ($n in $script:N.PSObject.Properties.Value) { if (Get-Inspect network $n) { $left += "network $n" } }
            foreach ($n in $script:I.PSObject.Properties.Value) { if (Get-Inspect image $n) { $left += "image $n" } }
            $labelled = @((& docker ps -a -q --filter 'label=example=agent-on-podman'), (& docker network ls -q --filter 'label=example=agent-on-podman'), (& docker volume ls -q --filter 'label=example=agent-on-podman'), (& docker image ls -a -q --filter 'label=example=agent-on-podman') | ForEach-Object { $_ } | Where-Object { $_ })
            $left += @($labelled | ForEach-Object { "labelled object $_" })
            $newCtr = @((& docker ps -a -q --no-trunc) | Where-Object { $_ -notin $script:Baseline.Containers })
            $newNet = @((& docker network ls -q --no-trunc) | Where-Object { $_ -notin $script:Baseline.Networks })
            $newVol = @((& docker volume ls -q) | Where-Object { $_ -notin $script:Baseline.Volumes })
            $left += @($newCtr | ForEach-Object { "new container $_" }) + @($newNet | ForEach-Object { "new network $_" }) + @($newVol | ForEach-Object { "new volume $_" })
            $left | Should -BeNullOrEmpty -Because 'nothing of this configuration is left'
            # Images the builds pulled as base layers (FROM) stay by design; list them, they are not objects of this configuration.
            $base = @(Get-ImageRefs | Where-Object { $_ -notin $script:Baseline.Images })
            Write-Check 'h' 'pass' "second plan exit 0; destroy left nothing; base images the builds pulled and left: $((@($base | ForEach-Object { ($_ -split ' ', 2)[1] }) -join ', '))"
        } catch { Write-Check 'h' 'fail' $_.Exception.Message; throw }
    }
}
