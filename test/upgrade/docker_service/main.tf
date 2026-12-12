resource "docker_secret" "s" {
  name = "tpdupg-svc-secret"
  data = base64encode("upgrade-me")
}

resource "docker_config" "c" {
  name = "tpdupg-svc-config"
  data = base64encode("upgrade = true\n")
}

resource "docker_service" "svc" {
  name     = "tpdupg-svc"
  image    = "alpine:3.20"
  command  = ["sleep", "3600"]
  replicas = 1
  env      = { TPD = "upgrade" }
  labels   = { "tpd.upgrade" = "service" }

  secrets {
    secret_id = docker_secret.s.id
    file_name = "svc_secret"
  }

  configs {
    config_id = docker_config.c.id
    file_name = "/svc_config"
  }

  update_config {
    parallelism = 1
    order       = "start-first"
  }

  restart_policy {
    condition = "on-failure"
  }
}
