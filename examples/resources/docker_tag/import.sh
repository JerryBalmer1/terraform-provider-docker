# Import by "SOURCE_IMAGE,TARGET_IMAGE". Read then checks that the target tag exists and points at the image
# the source names.
terraform import docker_tag.release "busybox:1.36,registry.example.com/busybox:release"
