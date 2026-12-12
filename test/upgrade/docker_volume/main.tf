resource "docker_volume" "vol" {
  name   = "tpdupg-vol"
  driver = "local"
  labels = { "tpd.upgrade" = "volume" }
}
