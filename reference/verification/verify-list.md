# Verify list (2026-12-07)

From `capability-matrix.csv`: rows where my side is `unverified`, `partial` or `no`. Ordered by how much an expert
user would care and how cheap the proof is.

## 1. Bring the comparison current

- `tools/parity` and `docs/guides/migrating-from-kreuzwerker.md` are pinned to kreuzwerker v4.6.0. The clone is at
  v4.7.0 plus 8 commits. New since the pin: compose change detection (#1003), cpus read back without replace (#1017),
  all device IDs kept in gpus (#1020), equivalent durations suppressed (#1011), no crash on a service without an
  endpoint spec (#1008), and after the tag: config/secret/network/plugin only dropped from state when really gone
  (#1025). Bump the pin and check each of the six against mine.

## 2. Environments (one harness matrix covers most)

| Environment | How | Rows it proves |
|---|---|---|
| Older Engines | `docker:<version>-dind` tags in the harness | Engine version support, `min_api_version` behaviour |
| Rootless | `docker:dind-rootless` | rootless |
| Podman | `podman system service` in a WSL distro | Podman socket |
| SELinux enforcing | Fedora or Rocky VM | bind mounts with relabel |
| Windows named pipe | `TF_ACC_NPIPE=1`, then put it in a gate | npipe |
| Windows containers | Docker Desktop in Windows-container mode | isolation |
| HTTPS proxy | squid container in front of the TLS node | proxy, plus the TLS diagnostic through it |
| No ssh client on the runner | minimal image, `ssh://` host | pure-Go SSH claim; also test a host alias that exists only in `~/.ssh/config` |

## 3. Registries with real token flows

Harbor locally; GHCR, ECR, ACR with real accounts. Also the known issue: image config from a plain-HTTP registry
that is not localhost.

## 4. kreuzwerker's open issues, turned into tests for mine

Each is a claim I can only make after a test: dual-stack IPv6 ports re-plan clean (#909), unset fields stay out of
the refresh diff (#962), static IP per network (#521), several tags of one image destroy cleanly (#513), job service
modes (#967), service swap settings and blkio_weight_device update (#993), cloud builders (#827), volume
driver_opts same as stack deploy (#966).

## 5. My own open items (already in `reference/_gen/deferred.json`)

- Build Cloud: fakes only, never the live service.
- buildx kubernetes driver: not built. Remote BuildKit over TLS: no test.
- Compose: models not run, `publish --app` missing, three known issues (build.ssh with a path, pre_start per_replica,
  use_api_socket), no watch/develop.
- Dockerfile labs-only `--unset` / `--reset` flags.
- Bake policy parsed, not evaluated.

## 6. Work through the 290 changelog cases

`kreuzwerker-changelog-cases.csv`. Most will be `n-a` (their SDK, their state migrations) or already covered by
field accounting. The ones that are not become tests.

## 7. Decisions that cost rows, not bugs

OpenTofu and Terraform below 1.10 are the only two rows where kreuzwerker is `yes` and mine is `no`. Docker Hub,
contexts, content trust and checkpoint are `no` on both.

## 8. From their open pull requests (2026-12-07)

`kreuzwerker-open-prs.csv`. Unshipped there, so each is a row I can claim once tested: Podman (#495, open since
2022), dual-stack ports (#910), per-network MAC actually applied (#1012), interrupted create still in state (#1016),
service delete waits for tasks (#1015), registry image dropped from state only on 404 (#1026), image import by name
(#161, #1006), name@digest output (#846), re-pull without replacement (#184). `oom_score_adj` (#1005) and octal
upload mode (#163) are already documented in mine. Per-resource daemon (#1033) is not in mine either.
