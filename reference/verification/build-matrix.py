#!/usr/bin/env python3
"""Regenerates capability-matrix.csv and kreuzwerker-changelog-cases.csv.

Usage (from the repo root): Invoke-Build Verification
  or: python reference/verification/build-matrix.py [<mine_root> <kreuzwerker_root> <out_dir>]
  Defaults: this repo, temp/terraform-provider-docker (git-ignored clone), this folder.

Type rows are generated from the docs/ folders of both repos. The hand-written rows
(HAND below) carry status from docs, deferred.json, go.mod and the issue tracker; the
'verified' column stays empty until a test or a manual run proves the row.
Status words: yes, no, partial, unverified (claimed or plausible, not proven), n/a.
"""
import csv, os, re, sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
args = sys.argv[1:]
mine = args[0] if len(args) > 0 else ROOT
kz = args[1] if len(args) > 1 else os.path.join(ROOT, "temp", "terraform-provider-docker")
out = args[2] if len(args) > 2 else HERE
if not os.path.isdir(os.path.join(kz, "docs")):
    sys.exit(f"kreuzwerker clone not found at {kz} (git clone https://github.com/kreuzwerker/terraform-provider-docker there)")
KINDS = ["resources", "data-sources", "actions", "ephemeral-resources", "list-resources", "functions"]
# kreuzwerker name -> my name, where the same thing has a different name
RENAMED = {("data-sources", "logs"): "container_logs"}

def names(root, kind):
    d = os.path.join(root, "docs", kind)
    return sorted(f[:-3] for f in os.listdir(d) if f.endswith(".md")) if os.path.isdir(d) else []

rows = []
for kind in KINDS:
    m, k = set(names(mine, kind)), set(names(kz, kind))
    k_mapped = {RENAMED.get((kind, n), n) for n in k}
    for n in sorted(m | k_mapped):
        rows.append(["types/" + kind, f"Is there a {kind[:-1].replace('-', ' ')} for {n}?",
                     "yes" if n in m else "no", "yes" if n in k_mapped else "no",
                     "docs/ folder listing of both repos", "apply the registry example", ""])

HAND = [
# area, question, mine, kreuzwerker, evidence, how to verify
("connect","Unix socket","yes","yes","both docs/index.md","harness",),
("connect","TCP with TLS client certs","yes","yes","both docs/index.md","harness TLS node"),
("connect","SSH with no ssh binary on the runner","yes","unverified","mine: ssh block, pure Go. kz: ssh_opts are flags appended for ssh://, which implies the ssh binary","run both in a container that has no ssh client"),
("connect","SSH ProxyJump / jump hosts","yes","unverified","mine: ssh.proxy_jump. kz: only through ssh_opts","two-hop lab"),
("connect","Honors ~/.ssh/config (Host aliases, IdentityFile)","yes","unverified","mine: Host aliases, HostName, User, Port, IdentityFile, ProxyJump and Include are read from ~/.ssh/config (provider_ssh.go). kz: would come from the ssh binary","ssh://alias host defined only in ~/.ssh/config"),
("connect","Windows named pipe (Docker Desktop)","partial","unverified","mine: TestAccNpipeSmoke is opt-in and outside the gates (deferred.json acceptance)","TF_ACC_NPIPE=1 on Windows; add to a gate"),
("connect","Docker CLI contexts","yes","yes","both docs/index.md","context pointing at harness"),
("connect","Pin or floor the Engine API version","yes","no","mine: api_version, min_api_version. kz index.md has neither","old dind tag"),
("connect","Works behind HTTPS_PROXY","yes","unverified","mine: works, TLS failures behind a proxy carry the TLS diagnostic naming the proxy host","squid in the harness"),
("connect","Older Engine versions (24.x 25.x 26.x 27.x 28.x)","unverified","unverified","mine: harness runs one Engine version. kz builds against docker v28.5.2 (go.mod)","matrix of docker:<ver>-dind tags"),
("connect","Rootless Docker","unverified","unverified","neither repo documents or tests it","docker:dind-rootless image in the harness"),
("connect","Podman socket (Docker-compatible API)","unverified","no","mine: docs never mention podman. kz: open PR #495 'Support podman' since 2022-12, 6 of 11 tasks","podman system service in WSL, point host at it"),
("connect","Finds the Docker or Podman socket when no host is set","yes","no","mine: rootless Docker, rootless Podman, /var/run/docker.sock, /run/podman/podman.sock (Windows: Docker Desktop pipe, Podman machine pipe); the answering socket is reported on docker_version. kz: fixed default only","Linux container with only $XDG_RUNTIME_DIR/docker.sock present and no host configured"),
("connect","Windows detection picks the Docker Desktop pipe (real pipe)","yes","no","mine: no host, DOCKER_HOST or context on Windows; docker_version reports the docker_engine pipe and the rule that chose it","TF_ACC_NPIPE=1 TestAccNpipeDetect"),
("connect","Upgrade from the last release (0.3.0) with an empty plan","yes","unverified","mine: apply with the released provider from the public registry, switch to the working-tree build, plan must be empty, destroy clean","Invoke-Build UpgradeTest"),
("connect","SSH server that has only an ed25519 host key","yes","unverified","mine: known_hosts decides which host key algorithm is offered first, as OpenSSH does","SELinux VM whose sshd offers only ed25519"),
("connect","Linux client end to end (provider and Terraform on Linux)","yes","unverified","mine: LinuxClientMatrix runs the smoke set from a Linux container on the harness network","Invoke-Build LinuxClientMatrix"),
("connect","SELinux-enforcing host (bind mounts with :z/:Z)","unverified","unverified","both document relabel options, neither tests on an enforcing host","Fedora or Rocky VM"),
("connect","Windows containers (process / hyperv isolation)","unverified","unverified","both document isolation; no Windows-container test in either","Docker Desktop switched to Windows containers"),
("auth","Registry credentials from docker config.json","yes","yes","both docs/index.md","harness registry"),
("auth","Docker credential helpers (credsStore / credHelpers)","yes","unverified","mine: opt-in allow_credential_helpers. kz docs do not say","docker-credential-pass or wincred"),
("auth","Write-only passwords (never in state)","yes","no","mine: password_wo. kz docs have no _wo argument","inspect state after apply"),
("auth","Ephemeral registry login / token / swarm join tokens","yes","no","mine: 4 ephemeral resources. kz: none","inspect plan and state"),
("auth","AWS ECR, Azure ACR, GHCR, Harbor token flows","unverified","unverified","mine: ghcr example needs real credentials and is swapped out in the test (deferred.json example). kz: fixes in changelog, no live test seen","real accounts; Harbor runs locally"),
("auth","Plain-HTTP remote registry for image config","yes","unverified","mine: a registry the daemon lists in insecure-registries is read over plain HTTP","registry on a non-localhost plain HTTP address"),
("container","Per-network MAC address","yes","partial","both docs. kz: open PR #1012 says networks_advanced mac_address is not applied","inspect"),
("container","Static IPv4/IPv6 per network","yes","unverified","mine docs. kz: open issue #521 (no static IP set)","inspect"),
("container","Dual-stack IPv6 port bindings without a diff on every apply","unverified","no","kz: open issue #909, fix PR #910 unmerged since 2026-04","publish a port on a dual-stack host, re-plan"),
("container","Unset optional fields stay out of the refresh diff","unverified","no","kz: open issue #962. mine: examples require an empty second plan, pairwise compares state with inspect","terraform plan -refresh-only after apply"),
("container","GPUs / CDI devices","yes","yes","both docs; kz fixed device IDs in v4.7.0","GPU host"),
("container","device_cgroup_rules","yes","yes","both docs","inspect"),
("container","blkio_weight_device, in-place update","yes","no","mine docs. kz: open issue #993","cgroup v1 or io.weight host; harness cannot (deferred.json example blkio_weight)"),
("container","File upload with owner and group","yes","yes","both docs (kz v4.6.0)","stat inside container"),
("container","oom_score_adj","yes","no","mine docs. kz: open PR #1005","inspect"),
("container","Container from an interrupted create still lands in state","unverified","no","kz: open PR #1016","kill terraform mid-apply, re-plan"),
("connect","Several daemons from one provider config (per-resource daemon)","no","no","kz: open PR #1033. mine: no such argument in docs; provider aliases only","-"),
("image","name@sha256 digest exposed for stable pulls","unverified","no","kz: open PR #846. mine: docs mention digests in 31 pages, exact output not checked","example"),
("image","Import an image by name","unverified","no","kz: open PRs #161 and #1006","terraform import"),
("swarm","Service delete waits for tasks to end","unverified","no","kz: open PR #1015","destroy, then list tasks"),
("container","Explicit run state (running / stopped / paused) as desired state","yes","unverified","mine: docs/guides/container-state.md","manual scenario"),
("image","Several tags of one image without breaking destroy","unverified","no","kz: open issue #513","two tags, destroy one"),
("image","Multi-platform manifest list as a resource","yes","no","mine: docker_registry_manifest_list. kz: data source only","push to harness registry"),
("image","Push one platform of a local multi-platform image","partial","unverified","mine: deferred.json example registry_image app_arm64","containerd-store node that can reach the registry"),
("build","buildx builder resource","yes","yes","both docs","harness"),
("build","Docker Build Cloud (cloud driver)","unverified","no","mine: built, tested against fakes only (known_issue buildx-builder-cloud-unverified). kz: open issue #827","live Build Cloud account"),
("build","buildx kubernetes driver","no","unverified","mine: deferred.json partial_marker (needs client-go)","kind cluster"),
("build","Remote BuildKit over TCP+TLS","unverified","unverified","mine: deferred.json example (no reachable daemon in harness)","buildkitd with TLS"),
("build","Bake","yes","no","mine: docker_buildx_bake action. kz: none","example"),
("build","Bake target policy (Rego) evaluated","no","no","mine: parsed, not evaluated (deferred.json partial_marker)","-"),
("build","SBOM and provenance attestations","yes","yes","both docs (kz v4.3.0)","inspect with imagetools"),
("build","Dockerfile parsed into structured data / generated from blocks","yes","no","mine: data.docker_dockerfile. kz: none","example"),
("build","Dockerfile labs-only flags (ENV --unset, FROM --reset, LABEL --unset, VOLUME --unset)","no","n/a","mine: deferred.json upstream_surface; builds still work, the data source rejects or drops them","-"),
("compose","Compose project as a resource, no compose CLI needed","yes","yes","mine: in-process on compose-go. kz: links docker/compose/v2 as a Go library; zero exec.Command in internal/ non-test code","runner image without the docker CLI"),
("compose","Compose version it behaves like","5.7.x","2.35.1","mine: parity diff against compose v5.7.1 (reference/SOURCES.md). kz: go.mod docker/compose/v2 v2.35.1, compose-go v2.6.3","fixture using a field added after 2.35"),
("compose","Result diffed field by field against the real compose CLI","yes","unverified","mine: TestAccComposeParity, 13 fixtures","PreRelease"),
("compose","Detects out-of-band changes to the project","unverified","yes","kz: feat #1003 in v4.7.0","change a container by hand, re-plan"),
("compose","Compose actions (run, exec, build, pull, push, scale, restart ...)","yes","no","mine: 17 compose actions. kz: none","examples"),
("compose","models (Docker Model Runner)","partial","unverified","mine: recorded, never pulled or run; bindings ignored with a warning (deferred.json)","-"),
("compose","watch / develop","no","unverified","mine: inventory skip","-"),
("compose","publish --app","no","no","mine: deferred.json partial_marker","-"),
("compose","build.ssh entry with a path","partial","unverified","mine: known_issue compose-build-ssh-project-dropped (structured output lost)","fixture"),
("compose","pre_start with per_replica","partial","unverified","mine: known_issue compose-pre-start-per-replica (differs from compose)","fixture"),
("compose","use_api_socket","partial","unverified","mine: known_issue compose-use-api-socket-config-hash","fixture"),
("swarm","Init / join / leave a swarm from Terraform","yes","no","mine: docker_swarm_init, docker_swarm_node. kz: none","harness -Swarm"),
("swarm","Node labels, availability, promote/demote/drain","yes","no","mine: docker_node + node actions. kz: none","harness -Swarm"),
("swarm","Stack as a resource (docker stack deploy)","yes","no","mine: docker_stack. kz: none; open issue #966 compares against stack deploy","harness -Swarm"),
("swarm","ReplicatedJob / GlobalJob service modes","yes","no","mine docs. kz: open issue #967","harness -Swarm"),
("swarm","Service swap_bytes / memory_swappiness","yes","no","mine docs. kz: open issue #993","Engine that supports it"),
("swarm","Cluster (CSI) volumes","yes","unverified","mine docs. kz: release notes v3.8.0 say cluster volume was added; attribute not found by keyword in its docs","CSI plugin in harness"),
("swarm","Rotate CA / join tokens / unlock key; autolock","yes","no","mine: swarm_rotate_* and swarm_unlock actions. kz: none","harness -Swarm"),
("swarm","Service rollback / force update / scale as actions","yes","no","mine actions. kz: none","harness -Swarm"),
("terraform","Ephemeral resources (TF 1.10+)","yes","no","type listing","-"),
("terraform","List resources (TF 1.14+)","yes","no","type listing","-"),
("terraform","Provider functions","yes","no","type listing","-"),
("terraform","Works on Terraform older than 1.10","no","yes","mine: README says actions and list need 1.14, _wo 1.11, ephemeral 1.10; required_version >= 1.14.0 in the quick start. kz: SDKv2 + framework mux","-"),
("terraform","Works on Terraform 1.10","unverified","yes","mine: smoke set under Terraform 1.10.5 via Invoke-Build TerraformMatrix. kz: SDKv2 + framework mux","Invoke-Build TerraformMatrix"),
("terraform","Works on Terraform 1.11","unverified","yes","mine: smoke set under Terraform 1.11.4 via Invoke-Build TerraformMatrix. kz: SDKv2 + framework mux","Invoke-Build TerraformMatrix"),
("terraform","Works on Terraform 1.13","unverified","yes","mine: smoke set under Terraform 1.13.5 via Invoke-Build TerraformMatrix. kz: SDKv2 + framework mux","Invoke-Build TerraformMatrix"),
("connect","Rootless Podman (Docker-compatible API)","yes","no","mine: PodmanMatrix runs the smoke set and the image build on the harness node's rootless service (user podman, uid 1000) as well as the rootful one. kz: open PR #495 'Support podman'","Invoke-Build PodmanMatrix (second pass, Invoke-E2E -PodmanRootless)"),
("build","Build an image from a Dockerfile on Podman (classic builder) and run it","yes","unverified","mine: POST /build (the default builder) against Podman's Docker-compatible API; Podman has no BuildKit daemon API, so builder = classic is the path there. kz: not run on Podman","Invoke-Build PodmanMatrix, TestAccImageBuildRun"),
("agent-on-podman","All three images build and all three containers reach running","yes","unverified","mine: examples/guides/agent-on-podman, check a of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("agent-on-podman","The Claude Code CLI's version command exits 0 inside the agent container","yes","unverified","mine: examples/guides/agent-on-podman, check b of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("agent-on-podman","Each uploaded config file exists at its path, is owned by the non-root user and matches its output hash","yes","unverified","mine: examples/guides/agent-on-podman, check c of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("agent-on-podman","MCP initialize and tools/list sent to the router from the agent container return the test tool","yes","unverified","mine: examples/guides/agent-on-podman, check d of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("agent-on-podman","From the agent container the MCP server and an outside address are not reachable","yes","unverified","mine: examples/guides/agent-on-podman, check e of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("agent-on-podman","The agent container has no credential-looking environment variables, no engine socket, and runs as non-root","yes","unverified","mine: examples/guides/agent-on-podman, check f of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("agent-on-podman","A CLI subcommand that lists configured MCP servers runs without a login","yes","unverified","mine: examples/guides/agent-on-podman, check g of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("agent-on-podman","A second apply is an empty plan and destroy leaves no containers, networks, volumes or images","yes","unverified","mine: examples/guides/agent-on-podman, check h of the PodmanAgentTest suite (no API key, login or token). kz: not run","Invoke-Build PodmanAgentTest, PodmanAgentTestRootless"),
("terraform","OpenTofu","no","yes","mine: decision, Terraform only. kz README shows registry.opentofu.org source","-"),
("terraform","terraform import for every resource","unverified","unverified","both document import on most resources","import each example"),
("terraform","Ownership labels on everything it creates","yes","no","mine: provider owner argument","inspect labels"),
("not-covered","Docker Hub (repos, teams, tokens)","no","no","mine: out of scope by owner decision (37 hub:* items in reference/inventory.json are skips); pull and push with Hub credentials stay supported. Docker publishes docker/docker for Hub management: https://registry.terraform.io/providers/docker/docker","-"),
("not-covered","docker context create/update","no","no","mine: inventory skip cli-only:context","-"),
("not-covered","Content trust (docker trust)","no","no","mine: inventory skip cli-only:trust","-"),
("not-covered","Checkpoint / restore","no","no","mine: inventory skip cli-only:checkpoint","-"),
("not-covered","CLI plugins: scout, model, mcp, sandbox, desktop, dhi, offload ...","no","no","mine: inventory skip plugin:*","-"),
("parity-4.7","A container's CPU limit is read back from the daemon, and changing it updates in place","yes","yes","kz: fix #1017 in v4.7.0 (cpus). mine: nano_cpus, updated in place","TestAccContainerVerify47_cpusReadBack"),
("parity-4.7","Every device ID in a GPU or device request is kept","yes","yes","kz: fix #1020 in v4.7.0 (gpus). mine: gpus = device=... and device_requests.device_ids","TestVerify47_deviceIDsKept; a daemon-side run needs a GPU or CDI spec"),
("parity-4.7","Equivalent time durations (60s and 1m) produce no diff","yes","yes","kz: fix #1011 in v4.7.0 (diff suppress on healthcheck and service update_config durations). mine: keeps the configured spelling on read-back","TestAccContainerVerify47_durationSpelling, TestAccServiceVerify47_durationSpelling"),
("parity-4.7","A swarm service with no endpoint spec yet is read without crashing","yes","yes","kz: fix #1008 in v4.7.0. mine: Spec.EndpointSpec nil is skipped on read","TestAccServiceVerify47_noEndpointSpec"),
("parity-4.7","A config, secret, network or plugin leaves state only when the daemon says it is gone, not on a transient error","yes","yes","kz: fix #1025 in v4.7.0. mine: only a not-found error removes the resource","TestAcc{Network,DockerConfig,Secret,Plugin}Verify47_transientRead"),
("project","Maintainers","1","1","kz release notes v3.9.0 name one maintainer","-"),
("project","Latest release seen","0.1.1","4.7.0 (2026-11-11)","kz CHANGELOG.md in the clone","-"),
]
for r in HAND:
    rows.append([r[0], r[1], r[2], r[3], r[4], r[5], ""])

with open(os.path.join(out, "capability-matrix.csv"), "w", newline="", encoding="utf-8") as f:
    w = csv.writer(f, lineterminator="\n")
    w.writerow(["area", "does it do this?", "JerryBalmer1/docker", "kreuzwerker/docker", "evidence", "how to verify", "verified (date + how)"])
    w.writerows(rows)

# kreuzwerker changelog: every Feat and Fix that is not a dependency bump = a case to check against mine
# Answers typed into the cases CSV ("handled?" and "test or note") survive regeneration: they are read back from
# the existing file by case id (version + PR number, or version + a slug of the title when there is no PR).
def case_id(ver, title, pr, seen):
    base = f"{ver}-{pr}" if pr else f"{ver}-" + re.sub(r"[^a-z0-9]+", "-", title.lower()).strip("-")[:40]
    cid, n = base, 2
    while cid in seen:
        cid, n = f"{base}-{n}", n + 1
    seen.add(cid)
    return cid
old_answers, _seen = {}, set()
_cases_path = os.path.join(out, "kreuzwerker-changelog-cases.csv")
if os.path.exists(_cases_path):
    with open(_cases_path, newline="", encoding="utf-8") as f:
        for r in list(csv.reader(f))[1:]:
            cid = r[7] if len(r) > 7 and r[7] else case_id(r[0], r[3], r[4], _seen)
            old_answers[cid] = (r[5], r[6])
case_seen = set()
cases, ver, date, sec = [], "", "", ""
for line in open(os.path.join(kz, "CHANGELOG.md"), encoding="utf-8"):
    m = re.match(r"## \[(v[^\]]+)\].*\((\d{4}-\d\d-\d\d)\)", line)
    if m: ver, date = m.group(1), m.group(2); continue
    m = re.match(r"### (\w+)", line)
    if m: sec = m.group(1); continue
    if line.startswith("* ") and sec in ("Feat", "Fix"):
        t = line[2:].strip()
        if re.search(r"update (module|dependency)|\bdeps\b|digest", t, re.I): continue
        pr = re.search(r"\(#(\d+)\)", t)
        t = re.sub(r"\s*\(\[#\d+\].*$", "", t)
        prn = pr.group(1) if pr else ""
        cid = case_id(ver, t, prn, case_seen)
        handled, note = old_answers.get(cid, ("", ""))
        cases.append([ver, date, sec, t, prn, handled, note, cid])
with open(os.path.join(out, "kreuzwerker-changelog-cases.csv"), "w", newline="", encoding="utf-8") as f:
    w = csv.writer(f, lineterminator="\n")
    w.writerow(["kz version", "date", "type", "what they added or fixed", "PR", "mine: handled? (yes/no/n-a)", "test or note", "id"])
    w.writerows(cases)
print("matrix rows", len(rows), "| type rows", len(rows) - len(HAND), "| changelog cases", len(cases))

# ---- Markdown renderings of the two CSVs (the CSVs stay the source; never edit the .md files) ----
def cell(s):
    return str(s).replace("|", "\\|").replace("\n", " ").strip() or " "

def md_table(header, body):
    lines = ["| " + " | ".join(cell(h) for h in header) + " |", "|" + "---|" * len(header)]
    lines += ["| " + " | ".join(cell(c) for c in r) + " |" for r in body]
    return "\n".join(lines)

def read_csv(name):
    with open(os.path.join(out, name), newline="", encoding="utf-8") as f:
        r = list(csv.reader(f))
    return r[0], r[1:]

GENERATED = "<!-- generated by build-matrix.py from {src}; edit the CSV (or HAND in the script), not this file -->"

# capability-matrix.md: one collapsible section per area, a count line in each summary
hdr, body = read_csv("capability-matrix.csv")
areas = []
for r in body:
    if r[0] not in areas: areas.append(r[0])
parts = ["# Capability matrix: JerryBalmer1/docker vs kreuzwerker/docker", "",
         GENERATED.format(src="capability-matrix.csv"), "",
         "Status words: `yes`, `no`, `partial`, `unverified` (documented or plausible, not proven on that environment), `n/a`.",
         "A `yes` is a claim from docs until the verified column is filled.", "",
         md_table(["area", "rows", "mine yes / theirs no", "theirs yes / mine no", "mine unverified, partial or no", "verified"],
                  [[a, sum(1 for r in body if r[0] == a),
                    sum(1 for r in body if r[0] == a and r[2] == "yes" and r[3] == "no"),
                    sum(1 for r in body if r[0] == a and r[3] == "yes" and r[2] == "no"),
                    sum(1 for r in body if r[0] == a and r[2] in ("unverified", "partial", "no")),
                    sum(1 for r in body if r[0] == a and r[6].strip())] for a in areas]), ""]
for a in areas:
    rs = [r[1:] for r in body if r[0] == a]
    parts += [f"<details>", f"<summary><b>{a}</b> ({len(rs)} rows)</summary>", "", md_table(hdr[1:], rs), "", "</details>", ""]
open(os.path.join(out, "capability-matrix.md"), "w", encoding="utf-8", newline="\n").write("\n".join(parts))

# kreuzwerker-changelog-cases.md: one collapsible section per major version line
hdr, body = read_csv("kreuzwerker-changelog-cases.csv")
majors = []
for r in body:
    mj = r[0].split(".")[0]
    if mj not in majors: majors.append(mj)
parts = ["# kreuzwerker changelog cases", "", GENERATED.format(src="kreuzwerker-changelog-cases.csv"), "",
         f"{len(body)} features and fixes, dependency bumps removed. Each is something a user asked for or hit.", ""]
for mj in majors:
    rs = [r for r in body if r[0].split(".")[0] == mj]
    done = sum(1 for r in rs if r[5].strip())
    parts += ["<details>", f"<summary><b>{mj}.x</b> ({len(rs)} cases, {done} answered)</summary>", "", md_table(hdr, rs), "", "</details>", ""]
open(os.path.join(out, "kreuzwerker-changelog-cases.md"), "w", encoding="utf-8", newline="\n").write("\n".join(parts))
# kreuzwerker-open-prs.md: hand-kept CSV (pasted from their open PR list), rendered as one table
hdr, body = read_csv("kreuzwerker-open-prs.csv")
parts = ["# kreuzwerker open pull requests", "", GENERATED.format(src="kreuzwerker-open-prs.csv"), "",
         "Open PRs are work their users wanted that has not shipped. Source: their open PR list as pasted on 2026-12-07.", "",
         md_table(hdr, [r for r in body if r[2] != "deps"]), "",
         "<details>", "<summary>dependency bumps</summary>", "", md_table(hdr, [r for r in body if r[2] == "deps"]), "", "</details>", ""]
open(os.path.join(out, "kreuzwerker-open-prs.md"), "w", encoding="utf-8", newline="\n").write("\n".join(parts))
print("wrote capability-matrix.md, kreuzwerker-changelog-cases.md and kreuzwerker-open-prs.md")
