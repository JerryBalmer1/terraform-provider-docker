resource "docker_image" "alpine" {
  name         = "alpine:3.20"
  keep_locally = false
}

resource "docker_network" "net" {
  name = "tpdupg-ct-net"
}

resource "docker_volume" "data" {
  name = "tpdupg-ct-data"
}

resource "docker_container" "app" {
  name    = "tpdupg-ct"
  image   = docker_image.alpine.name
  command = ["sleep", "3600"]
  env     = { TPD = "upgrade", MODE = "test" }
  labels  = { "tpd.upgrade" = "container" }
  restart = "no"

  networks = {
    (docker_network.net.name) = { aliases = ["upgrade-app"] }
  }

  mounts {
    type   = "volume"
    source = docker_volume.data.name
    target = "/data"
  }

  mounts {
    type   = "tmpfs"
    target = "/scratch"
  }

  healthcheck {
    test     = ["CMD", "true"]
    interval = "10s"
    timeout  = "3s"
    retries  = 2
  }
}
