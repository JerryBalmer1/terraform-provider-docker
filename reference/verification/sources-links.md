# Where to get the latest (2026-12-07)

Pins and byte-exact copies are in `reference/SOURCES.md` and `reference/upstream/`. This file is the list of places
to look for what changed and what people are hitting.

## Specs (the source of truth for fields)

| Layer | Spec | Changes |
|---|---|---|
| Engine API | https://docs.docker.com/reference/api/engine/ and https://github.com/moby/moby/blob/master/api/swagger.yaml | https://docs.docker.com/reference/api/engine/version-history/ |
| Engine | https://docs.docker.com/engine/ | https://docs.docker.com/engine/release-notes/ and https://github.com/moby/moby/releases |
| Docker CLI | https://docs.docker.com/reference/cli/docker/ | https://github.com/docker/cli/releases |
| Compose file | https://github.com/compose-spec/compose-spec and https://docs.docker.com/reference/compose-file/ | commits on compose-spec main (no tags) |
| Compose loader | https://github.com/compose-spec/compose-go | https://github.com/compose-spec/compose-go/releases |
| Compose CLI | https://docs.docker.com/reference/cli/docker/compose/ | https://github.com/docker/compose/releases |
| Swarm | https://docs.docker.com/engine/swarm/ (API is part of the Engine swagger) | https://github.com/moby/swarmkit |
| Buildx / Bake | https://github.com/docker/buildx/tree/master/docs and https://docs.docker.com/build/bake/reference/ | https://github.com/docker/buildx/releases |
| BuildKit / Dockerfile | https://docs.docker.com/reference/dockerfile/ | https://github.com/moby/buildkit/releases |
| Docker Hub API | https://docs.docker.com/reference/api/hub/latest/ | same page (only latest is served) |
| Registry protocol | https://github.com/opencontainers/distribution-spec and https://github.com/opencontainers/image-spec | releases of each |

## Environments to test against

| Environment | Reference |
|---|---|
| Rootless Docker | https://docs.docker.com/engine/security/rootless/ |
| Docker-in-Docker image tags (versions, rootless variant) | https://hub.docker.com/_/docker |
| Podman's Docker-compatible API | https://docs.podman.io/en/latest/_static/api.html |
| containerd image store | https://docs.docker.com/engine/storage/containerd/ |
| Docker Build Cloud | https://docs.docker.com/build-cloud/ |
| Harbor (token auth registry, runs locally) | https://goharbor.io/docs/ |

## Where users report problems (the pile to mine)

| Tracker | Why |
|---|---|
| https://github.com/kreuzwerker/terraform-provider-docker/issues (open and closed) | What Terraform users of a Docker provider hit. Closed issues are the bigger pile. |
| https://github.com/kreuzwerker/terraform-provider-docker/blob/master/CHANGELOG.md | Already extracted into `kreuzwerker-changelog-cases.csv`. |
| https://github.com/moby/moby/issues | Daemon behaviour that looks like a provider bug (defaults injected, API differences by version). |
| https://github.com/docker/compose/issues | Compose behaviour my in-process implementation has to match. |
| https://github.com/docker/buildx/issues and https://github.com/moby/buildkit/issues | Build, cache, attestation edge cases. |
| https://github.com/docker/cli/issues | Contexts, credential helpers, config.json handling. |
| https://github.com/containers/podman/issues (label: compat API) | Where Podman's API differs from Docker's. |

## Terraform side

| What | Link |
|---|---|
| Plugin Framework (actions, ephemeral, list resources, functions) | https://developer.hashicorp.com/terraform/plugin/framework |
| Terraform releases | https://github.com/hashicorp/terraform/releases |
| Publishing rules for the Registry | https://developer.hashicorp.com/terraform/registry/providers/publishing |
| The other provider | https://registry.terraform.io/providers/kreuzwerker/docker/latest and https://github.com/kreuzwerker/terraform-provider-docker |
| Mine | https://registry.terraform.io/providers/JerryBalmer1/docker/latest and https://github.com/JerryBalmer1/terraform-provider-docker |
