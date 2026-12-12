resource "docker_secret" "s" {
  name   = "tpdupg-secret"
  data   = base64encode("upgrade-me")
  labels = { "tpd.upgrade" = "secret" }
}
