data "docker_version" "engine" {}

output "engine" {
  value = {
    platform    = data.docker_version.engine.platform_name
    version     = data.docker_version.engine.version.version
    api_version = data.docker_version.engine.version.api_version
    min_api     = data.docker_version.engine.version.min_api_version
    # The host in use and the rule that chose it (a detected socket when the
    # provider block, DOCKER_HOST and the Docker context name none).
    engine_host        = data.docker_version.engine.engine_host
    engine_host_source = data.docker_version.engine.engine_host_source
  }
}
