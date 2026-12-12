resource "docker_config" "c" {
  name   = "tpdupg-config"
  data   = base64encode("upgrade = true\n")
  labels = { "tpd.upgrade" = "config" }
}
