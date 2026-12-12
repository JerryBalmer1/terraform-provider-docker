# Local mode: containers, a network and a volume on the single-host daemon (the plain pass).
resource "docker_compose" "proj" {
  name              = "tpdupg"
  project_directory = path.module
  env               = { TAG = "3.20" }

  content = <<-EOT
    services:
      app:
        image: alpine:$${TAG}
        command: ["sleep", "3600"]
        labels:
          tpd.upgrade: compose
        volumes: ["data:/data"]
    volumes:
      data: {}
  EOT
}
