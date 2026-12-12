resource "docker_network" "net" {
  name   = "tpdupg-net"
  driver = "bridge"
  labels = { "tpd.upgrade" = "network" }

  ipam_config {
    subnet  = "10.231.0.0/24"
    gateway = "10.231.0.1"
  }
}
