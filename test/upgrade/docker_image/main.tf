# Pull; keep_locally = false so destroy removes the image again.
resource "docker_image" "alpine" {
  name         = "alpine:3.20"
  keep_locally = false
  triggers     = { purpose = "tpd-upgrade" }
}
