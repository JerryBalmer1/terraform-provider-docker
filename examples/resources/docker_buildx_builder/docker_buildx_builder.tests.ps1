# Example test for examples/resources/docker_buildx_builder, on the dind harness (Invoke-Build ExampleTests). Module: test/TfDockerTest.
BeforeDiscovery { Import-Module (Join-Path $PSScriptRoot '../../../test/TfDockerTest') -Force }
BeforeAll { Import-Module (Join-Path $PSScriptRoot '../../../test/TfDockerTest') -Force }

Describe 'examples/resources/docker_buildx_builder' -Tag 'example', 'resources' {
    # The remote builder runs against the harness's buildkit service: buildkitd over TCP with mutual TLS (compose service
    # `buildkit`, TF_ACC_BUILDKIT_TLS_ADDR = tcp://127.0.0.1:12386), the server certificate of tlsnode (SAN localhost) and
    # the harness client certificate. Only the cloud builder (with its output) needs Docker Build Cloud and Hub
    # credentials: removed (see examples.json).
    It 'applies, re-plans empty and destroys' -Skip:(-not (Test-TfHarness) -or -not $env:TF_ACC_BUILDKIT_TLS_ADDR) {
        Invoke-TfExample -Path $PSScriptRoot -RemoveBlock '^resource "docker_buildx_builder" "cloud"', '^output "cloud_builder"' `
            -Replace ([ordered]@{
                'tcp://buildkit.internal:1234' = $env:TF_ACC_BUILDKIT_TLS_ADDR
                'buildkit.internal'            = 'localhost'
            }) `
            -Files @{
                'certs/ca.pem'          = [IO.File]::ReadAllText($env:TF_ACC_TLS_CA)
                'certs/client-cert.pem' = [IO.File]::ReadAllText($env:TF_ACC_TLS_CERT)
                'certs/client-key.pem'  = [IO.File]::ReadAllText($env:TF_ACC_TLS_KEY)
            }
    }
}
