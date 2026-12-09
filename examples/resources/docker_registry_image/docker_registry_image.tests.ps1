# Example test for examples/resources/docker_registry_image, on the dind harness (Invoke-Build ExampleTests). Module: test/TfDockerTest.
BeforeDiscovery { Import-Module (Join-Path $PSScriptRoot '../../../test/TfDockerTest') -Force }
BeforeAll { Import-Module (Join-Path $PSScriptRoot '../../../test/TfDockerTest') -Force }

Describe 'examples/resources/docker_registry_image' -Tag 'example', 'resources' {
    # Runs on cdnode (containerd image store), the only node that can hold one multi-platform image and push one of its
    # platforms. cdnode reaches the harness registry as 127.0.0.1:12380 (the cdnode-registry-bridge service), the same name
    # the provider process uses for the digest checks and the DELETE.
    It 'applies, pushes one platform of a multi-platform image, re-plans empty and destroys' -Skip:(-not (Test-TfHarness) -or -not $env:TF_ACC_CONTAINERD_HOST) {
        $reg = $env:TF_ACC_REGISTRY
        # The local multi-platform image the example's app_arm64 resource pushes one platform of: built for amd64 and
        # arm64 without running anything (FROM scratch), loaded into cdnode's containerd image store.
        $prereq = [ordered]@{
            'main.tf'        = @"
resource "docker_image" "multi" {
  name = "$reg/team/app-arm64:1.0"
  build {
    context   = "`${path.module}/ctx"
    builder   = "buildkit"
    platforms = ["linux/amd64", "linux/arm64"]
  }
}
"@
            'ctx/Dockerfile' = "FROM scratch`nCOPY Dockerfile /Dockerfile`n"
        }
        $verify = {
            param($ctx)
            # What the registry holds for app-arm64:1.0 is ONE platform manifest (arm64), not the two-platform index.
            $accept = 'application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
            $r = Invoke-WebRequest -Uri "http://$reg/v2/team/app-arm64/manifests/1.0" -Headers @{ Accept = $accept } -UseBasicParsing
            $body = if ($r.Content -is [byte[]]) { [Text.Encoding]::UTF8.GetString($r.Content) } else { [string]$r.Content }
            $m = $body | ConvertFrom-Json
            if ($m.manifests) { throw "the registry holds an index with $(@($m.manifests).Count) manifests for team/app-arm64:1.0; want the single linux/arm64 manifest" }
            $cfg = (Invoke-WebRequest -Uri "http://$reg/v2/team/app-arm64/blobs/$($m.config.digest)" -UseBasicParsing).Content
            if ($cfg -is [byte[]]) { $cfg = [Text.Encoding]::UTF8.GetString($cfg) }
            $c = $cfg | ConvertFrom-Json
            if ($c.architecture -ne 'arm64') { throw "team/app-arm64:1.0 in the registry is architecture '$($c.architecture)', want arm64" }
        }.GetNewClosure()
        Invoke-TfExample -Path $PSScriptRoot -Env @{ DOCKER_HOST = $env:TF_ACC_CONTAINERD_HOST } `
            -Replace @{ 'registry.example.com' = $reg } `
            -Files @{ 'app/Dockerfile' = "FROM $($env:TF_ACC_REGISTRY_NODES)/busybox:1.36`n" } `
            -Prerequisite $prereq -Verify $verify
    }
}
