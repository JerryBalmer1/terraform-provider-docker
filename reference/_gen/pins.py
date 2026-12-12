"""Upstream pins, read from reference/SOURCES.md (the single source), and the pin consistency gate.

merge.py imports sources_pins() for the inventory "pins" block, so no generator carries its own copy.
Run directly (Invoke-Build PinCheck, part of InventoryCheck) it checks every pinned version string in the
generators, the build scripts, tools/apiwatch/pinned.json, go.mod and the dind harness against SOURCES.md, and the
generated copies (reference/inventory.json, internal/provider/contract_gen.go) against what merge.py would write.
It also checks the upstream source citations of the repo's own sources (internal/provider/*.go, reference/_gen/fieldmap.d/*.json,
tools/**): "compose v5.7.1 pkg/compose/create.go:612", "compose-go v2.16.2 ...", "docker/cli v29.9.3 ...", "moby docker-v29.9.3 ...",
"buildx v0.38.2 ..." must name the tag SOURCES.md pins (see check_citations).
Stdlib only. Exit 0 clean, 1 on any mismatch (one MISMATCH line each), 2 when SOURCES.md cannot be read."""
import glob, json, os, re, sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.normpath(os.path.join(HERE, "..", ".."))
SOURCES_MD = os.path.join(ROOT, "reference", "SOURCES.md")

# Inventory pin key -> the SOURCES.md row(s) it comes from, by upstream URL. Rows that share a key must agree.
URL_KEYS = [
    (re.compile(r"github\.com/moby/moby/"), "engine_api"),
    (re.compile(r"github\.com/compose-spec/compose-spec/"), "compose_spec"),
    (re.compile(r"github\.com/compose-spec/compose-go/"), "compose_go"),
    (re.compile(r"github\.com/docker/compose/"), "compose_cli"),
    (re.compile(r"github\.com/docker/cli/"), "docker_cli"),
    (re.compile(r"github\.com/moby/buildkit/"), "dockerfile"),
    (re.compile(r"github\.com/docker/buildx/"), "buildx"),
]
PIN_CELL = re.compile(r"^(\S+) @ ([0-9a-f]{40})\b")
# Specs published only as a URL (Pass 7): pinned by version and the sha256 of the downloaded bytes. Kept apart from
# the git pins above: inventory.json carries them as "spec_pins", and contract_gen.go's contractPins does not (yet).
SPEC_KEYS = [
    (re.compile(r"docs\.docker\.com/reference/api/hub/"), "hub_api"),
]
SPEC_CELL = re.compile(r"^(\S+) @ sha256 ([0-9a-f]{64})\b.*?(?:downloaded (\d{4}-\d{2}-\d{2}))?\)?$")


class PinError(Exception):
    pass


def _rows(text):
    for line in text.splitlines():
        if not line.startswith("|") or line.startswith("|---"):
            continue
        cells = [c.strip() for c in line.strip().strip("|").split("|")]
        if len(cells) >= 4 and cells[0] != "layer":
            yield cells


def sources_pins(path=SOURCES_MD):
    """{key: (ref, sha)} from the SOURCES.md table, e.g. docker_cli -> ("v29.9.3", "5457...")."""
    with open(path, encoding="utf-8") as f:
        text = f.read()
    pins = {}
    for cells in _rows(text):
        url, cell = cells[2], cells[3]
        key = next((k for rx, k in URL_KEYS if rx.search(url)), None)
        if key is None:
            continue
        m = PIN_CELL.match(cell)
        if not m:
            raise PinError("SOURCES.md row %r: tag/SHA cell %r is not '<ref> @ <40-hex sha>'" % (cells[1][:40], cell))
        got = (m.group(1), m.group(2))
        if key in pins and pins[key] != got:
            raise PinError("SOURCES.md: rows for %s disagree: %s @ %s vs %s @ %s" % (key, pins[key][0], pins[key][1], got[0], got[1]))
        pins[key] = got
    missing = sorted({k for _, k in URL_KEYS} - set(pins))
    if missing:
        raise PinError("SOURCES.md: no row for %s" % ", ".join(missing))
    return pins


def spec_pins(path=SOURCES_MD):
    """{key: (version, sha256, download date)} for the URL-published specs, e.g. hub_api -> ("2-beta", "7c28...", "2026-11-11")."""
    with open(path, encoding="utf-8") as f:
        text = f.read()
    out = {}
    for cells in _rows(text):
        key = next((k for rx, k in SPEC_KEYS if rx.search(cells[2])), None)
        if key is None:
            continue
        m = SPEC_CELL.match(cells[3])
        if not m:
            raise PinError("SOURCES.md row %r: tag/SHA cell %r is not '<version> @ sha256 <64-hex> (... downloaded YYYY-MM-DD)'" % (cells[1][:40], cells[3]))
        out[key] = (m.group(1), m.group(2), m.group(3) or "")
    missing = sorted({k for _, k in SPEC_KEYS} - set(out))
    if missing:
        raise PinError("SOURCES.md: no row for %s" % ", ".join(missing))
    return out


def inventory_spec_pins(specs):
    """The inventory.json "spec_pins" block: "<version> @ sha256 <hex> (downloaded <date>)"."""
    return {k: "%s @ sha256 %s (downloaded %s)" % v for k, v in sorted(specs.items())}


def version(pins, key):
    """The bare version of a pin: v29.9.3 -> 29.9.3, api/v1.56.1 -> 1.56 (Engine API), dockerfile/1.29.0 -> 1.29.0."""
    ref = pins[key][0]
    if key == "engine_api":
        m = re.match(r"api/v(\d+\.\d+)\.\d+$", ref)
        if not m:
            raise PinError("SOURCES.md engine_api ref %r is not api/vX.Y.Z" % ref)
        return m.group(1)
    return ref.split("/")[-1].lstrip("v")


def inventory_pins(pins):
    """The inventory.json "pins" block (also contractPins in internal/provider/contract_gen.go)."""
    out = {}
    for _, key in URL_KEYS:
        ref, sha = pins[key]
        out[key] = ("%s (moby %s @ %s)" % (version(pins, key), ref, sha)) if key == "engine_api" else ("%s @ %s" % (ref, sha))
    return out


# ---- the gate

# Files that may carry a pinned version string (paths relative to the repo root; globs).
SCAN = [
    "reference/_gen/*.py",
    "terraform-provider-docker.build.ps1",
    "build/*.ps1",
    "tools/*/*.go",
    "tools/apiwatch/pinned.json",
    "go.mod",
    "test/harness/docker-compose.yml",
    "test/harness/Invoke-E2E.ps1",
    "test/harness/scripts/*",
]
# Hex tokens in scanned files that are not SOURCES.md pins, with the reason.
NOT_PINS = {
    "1a313708c9213de9f600cdf1d22e6ea32919719c": "kreuzwerker/docker v4.7.0 commit (tools/parity; a parity baseline, not a reference source)",
    # Harness image digests (test/harness/docker-compose.yml): the multi-arch index digest of the tag next to each.
    "beb4a68d9e4fe6b0f21ea774a0fde6c31f580dde6368939ed70100c5385b015e": "alpine/socat:1.8.0.3 image index digest (test/harness, not an upstream source)",
    "c5f8862f52499773af85bc07695b2379ef08e8002352b0df2c4864c91d78dabe": "moby/buildkit:v0.34.2 image index digest (test/harness, not an upstream source)",
    "3de2e64f0ca6efdac3e98557607dc0f23050037f3885016d5d5bfcf9950501b8": "ubuntu/squid:6.13-25.04_edge image index digest (test/harness, not an upstream source)",
    "a3d8aaa63ed8681a604f1dea0aa03f100d5895b6a58ace528858a7b332415373": "registry:2 (2.8.3) image index digest (test/harness, not an upstream source)",
}
# (pin key, regex with one group = the version as written). The group must equal version(pins, key).
VERSION_RULES = [
    ("docker_cli", re.compile(r"\bdocker:(\d+\.\d+\.\d+)-dind\b")),
    ("docker_cli", re.compile(r"\bEngine (\d+\.\d+\.\d+)\b")),
    ("docker_cli", re.compile(r"\bdocker_cli\"?\s*[:=]\s*\"v(\d+\.\d+\.\d+)")),
    ("docker_cli", re.compile(r"github\.com/docker/cli/tree/v(\d+\.\d+\.\d+)")),
    ("engine_api", re.compile(r"\bEngine API v?(\d+\.\d+)\b(?!\.)")),
    ("engine_api", re.compile(r"\"api_version\":\s*\"(\d+\.\d+)\"")),
    ("engine_api", re.compile(r"/engine/version/v(\d+\.\d+)\.yaml")),
    ("engine_api", re.compile(r"\bmoby api/v(\d+\.\d+)\.\d+")),
    ("compose_cli", re.compile(r"github\.com/docker/compose/(?:tree|releases/download)/v(\d+\.\d+\.\d+)")),
    ("compose_cli", re.compile(r"\bcompose_cli\"?\s*[:=]\s*\"v(\d+\.\d+\.\d+)")),
    ("compose_go", re.compile(r"github\.com/compose-spec/compose-go/v2 v(\d+\.\d+\.\d+)")),
    ("compose_go", re.compile(r"\bcompose_go\"?\s*[:=]\s*\"v(\d+\.\d+\.\d+)")),
    ("buildx", re.compile(r"github\.com/docker/buildx/tree/v(\d+\.\d+\.\d+)")),
    ("buildx", re.compile(r"\bbuildx\"?\s*[:=]\s*\"v(\d+\.\d+\.\d+)")),
    ("dockerfile", re.compile(r"\bdockerfile/(\d+\.\d+\.\d+)\b")),
]
HEX = re.compile(r"(?<![0-9A-Za-z])([0-9a-f]{40}|[0-9a-f]{64})(?![0-9A-Za-z])")


def scan_files(root):
    seen = []
    for pattern in SCAN:
        for p in sorted(glob.glob(os.path.join(root, pattern))):
            if os.path.isfile(p) and not p.endswith("_test.go") and p not in seen:
                seen.append(p)
    return seen


# ---- citations of upstream source files in the repo's own sources

# Where the repo cites upstream code ("compose v5.8.1 pkg/compose/create.go:641-655"): comments and reasons.
CITE_GLOBS = ["internal/provider/*.go", "reference/_gen/fieldmap.d/*.json"]
CITE_TREES = [("tools", (".go", ".json"))]
CITE_SKIP_DIRS = {"spec", "node_modules", ".git"}
CITE_MAX_BYTES = 2 * 1024 * 1024
# The accepted exceptions: a citation whose claim was verified against the OLD tag and no longer holds at the pinned one
# (upstream changed meaning), kept as written until the claim is rewritten. Every entry needs file, match (a text on the
# citing line) and reason; an entry that matches nothing fails (it is stale itself).
STALE_CITATIONS = os.path.join("reference", "_gen", "stale-citations.json")

# The name, then the tag, on one line or across a comment line break. Names are case-sensitive and the tag must follow the
# name directly, so "Compose v5.3.0" (a feature introduced in), "since v5.7", "moby client v0.6.2" (go.mod versions of
# libraries) and go.mod-derived "buildkit v0.34.2" never match. buildkit's pin is the Dockerfile frontend tag, so only
# "buildkit dockerfile/X.Y.Z" is a citation of it.
_SEP = r"(?:[ \t]+|[ \t]*\r?\n[ \t]*(?://[ \t]*)?)"
CITATION_RULES = [
    ("compose_cli", re.compile(r"(?<![\w.-])compose" + _SEP + r"(v\d+\.\d+(?:\.\d+)?)(?![\w.])")),
    ("compose_go", re.compile(r"(?<![\w.-])compose-go" + _SEP + r"(v\d+\.\d+(?:\.\d+)?)(?![\w.])")),
    ("docker_cli", re.compile(r"(?<![\w.-])docker/cli" + _SEP + r"(v\d+\.\d+(?:\.\d+)?)(?![\w.])")),
    ("docker_cli", re.compile(r"(?<![\w.-])moby" + _SEP + r"docker-(v\d+\.\d+(?:\.\d+)?)(?![\w.])")),  # the Engine release tag tracks the CLI
    ("buildx", re.compile(r"(?<![\w.-])buildx" + _SEP + r"(v\d+\.\d+(?:\.\d+)?)(?![\w.])")),
    ("dockerfile", re.compile(r"(?<![\w.-])buildkit" + _SEP + r"dockerfile/(\d+\.\d+\.\d+)(?![\w.])")),
    ("engine_api", re.compile(r"(?<![\w.-])moby" + _SEP + r"api/(v\d+\.\d+\.\d+)(?![\w.])")),
]


def _cite_matches_pin(token, want):
    """token as written (v5.8, v5.8.1, 1.29.0) against the pinned version: equal, or a leading part of it (v5.8 of v5.8.1)."""
    t, w = token.lstrip("v"), want.lstrip("v")
    return t == w or w.startswith(t + ".")


def citation_files(root):
    out = []
    for pattern in CITE_GLOBS:
        out += sorted(glob.glob(os.path.join(root, pattern)))
    for tree, exts in CITE_TREES:
        for d, dirs, files in os.walk(os.path.join(root, tree)):
            dirs[:] = sorted(x for x in dirs if x not in CITE_SKIP_DIRS)
            out += [os.path.join(d, f) for f in sorted(files) if f.endswith(exts)]
    return [p for p in out if os.path.isfile(p) and os.path.getsize(p) <= CITE_MAX_BYTES]


def check_citations(root, pins, allow_path=None):
    """Every citation naming a tag other than the pinned one, as 'path:line: text'. allow_path: the JSON list of accepted
    exceptions (default reference/_gen/stale-citations.json under root); an exception that matches no citation is reported too."""
    allow_path = allow_path or os.path.join(root, STALE_CITATIONS)
    allow = []
    if os.path.exists(allow_path):
        with open(allow_path, encoding="utf-8") as f:
            allow = json.load(f).get("accepted", [])
        for a in allow:
            if not (a.get("file") and a.get("match") and a.get("reason")):
                return ["%s: every entry needs file, match and reason: %r" % (STALE_CITATIONS, a)]
    used = set()
    problems = []
    for path in citation_files(root):
        rel = os.path.relpath(path, root).replace(os.sep, "/")
        with open(path, encoding="utf-8", errors="replace", newline="") as f:
            text = f.read()
        lines = text.split("\n")
        for key, rx in CITATION_RULES:
            ref = pins[key][0]
            want = version(pins, key)
            for m in rx.finditer(text):
                tok = m.group(1)
                if ("api/" + tok == ref) if key == "engine_api" else _cite_matches_pin(tok, want):
                    continue
                n = text.count("\n", 0, m.start()) + 1
                line = lines[n - 1]
                hit = next((i for i, a in enumerate(allow) if a["file"] == rel and a["match"] in line), None)
                if hit is not None:
                    used.add(hit)
                    continue
                problems.append("%s:%d: citation %r names %s, SOURCES.md pins %s (fix the citation; if upstream changed meaning and the "
                                "claim cannot be restated yet, list it with a reason in %s)"
                                % (rel, n, " ".join(m.group(0).split()).replace("// ", ""), tok, ref, STALE_CITATIONS))
    for i, a in enumerate(allow):
        if i not in used:
            problems.append("%s: accepted exception %s %r matches no stale citation (drop it)" % (STALE_CITATIONS, a["file"], a["match"]))
    return problems


def check(root=ROOT, sources=None):
    """Every mismatch as 'path:line: text'. An empty list means every pin agrees with SOURCES.md."""
    sources = sources or os.path.join(root, "reference", "SOURCES.md")
    with open(sources, encoding="utf-8") as f:
        src_text = f.read()
    pins = sources_pins(sources)
    problems = []
    for path in scan_files(root):
        rel = os.path.relpath(path, root).replace(os.sep, "/")
        with open(path, encoding="utf-8", errors="replace") as f:
            lines = f.read().splitlines()
        for n, line in enumerate(lines, 1):
            for m in HEX.finditer(line):
                tok = m.group(1)
                if tok not in src_text and tok not in NOT_PINS:
                    problems.append("%s:%d: hash %s is not in SOURCES.md" % (rel, n, tok))
            for key, rx in VERSION_RULES:
                for m in rx.finditer(line):
                    want = version(pins, key)
                    if m.group(1) != want:
                        problems.append("%s:%d: %s %s, SOURCES.md pins %s (%s)" % (rel, n, key, m.group(1), want, m.group(0)))
    problems += check_citations(root, pins)
    # Terraform versions of TerraformMatrix: the SOURCES.md rows (releases.hashicorp.com/terraform/<v>/) == the array in build/tfmatrix.tasks.ps1.
    tf_src = re.findall(r"releases\.hashicorp\.com/terraform/(\d+\.\d+\.\d+)/", src_text)
    tf_file = os.path.join(root, "build", "tfmatrix.tasks.ps1")
    if tf_src and os.path.exists(tf_file):
        with open(tf_file, encoding="utf-8") as f:
            m = re.search(r"^\$TfMatrixVersions\s*=\s*(.+)$", f.read(), re.M)
        got_tf = re.findall(r"'(\d+\.\d+\.\d+)'", m.group(1)) if m else []
        if got_tf != tf_src:
            problems.append("build/tfmatrix.tasks.ps1: $TfMatrixVersions %s, SOURCES.md pins %s" % (got_tf, tf_src))
    # govulncheck of VulnCheck: the SOURCES.md row (golang.org/x/vuln/cmd/govulncheck@<v>) == $GovulncheckVersion in build/vulncheck.tasks.ps1.
    vuln_src = sorted(set(re.findall(r"govulncheck@(v\d+\.\d+\.\d+)", src_text)))
    vuln_file = os.path.join(root, "build", "vulncheck.tasks.ps1")
    if vuln_src and os.path.exists(vuln_file):
        with open(vuln_file, encoding="utf-8") as f:
            vtext = f.read()
        m = re.search(r"^\$GovulncheckVersion\s*=\s*'(v\d+\.\d+\.\d+)'", vtext, re.M)
        got_v = m.group(1) if m else None
        if [got_v] != vuln_src:
            problems.append("build/vulncheck.tasks.ps1: $GovulncheckVersion %s, SOURCES.md pins %s" % (got_v, vuln_src))
        for other in sorted(set(re.findall(r"govulncheck@(v\d+\.\d+\.\d+)", vtext)) - set(vuln_src)):
            problems.append("build/vulncheck.tasks.ps1: govulncheck@%s, SOURCES.md pins %s" % (other, vuln_src))
    # Rocky Linux image of SELinuxMatrix: the SOURCES.md row (image file name + sha256) == $RockyImageName / $RockyImageSha256 in build/selinuxmatrix.tasks.ps1.
    rocky_src = re.findall(r"rockylinux\.org/pub/rocky/9/images/x86_64/(Rocky-9-GenericCloud-Base-[\w.\-]+\.qcow2) \| [^|]*@ sha256 ([0-9a-f]{64})", src_text)
    rocky_file = os.path.join(root, "build", "selinuxmatrix.tasks.ps1")
    if rocky_src and os.path.exists(rocky_file):
        with open(rocky_file, encoding="utf-8") as f:
            rtext = f.read()
        mn = re.search(r"^\$RockyImageName\s*=\s*'([^']+)'", rtext, re.M)
        ms = re.search(r"^\$RockyImageSha256\s*=\s*'([0-9a-f]{64})'", rtext, re.M)
        got_r = [(mn.group(1) if mn else None, ms.group(1) if ms else None)]
        if got_r != rocky_src:
            problems.append("build/selinuxmatrix.tasks.ps1: $RockyImageName/$RockyImageSha256 %s, SOURCES.md pins %s" % (got_r, rocky_src))
    # Generated copies of the pins block.
    want = inventory_pins(pins)
    want_specs = inventory_spec_pins(spec_pins(sources))
    inv_path = os.path.join(root, "reference", "inventory.json")
    if os.path.exists(inv_path):
        with open(inv_path, encoding="utf-8") as f:
            inv = json.load(f)
        got = inv.get("pins", {})
        for k in sorted(set(want) | set(got)):
            if got.get(k) != want.get(k):
                problems.append("reference/inventory.json: pins.%s %r, SOURCES.md gives %r (run Invoke-Build Inventory)" % (k, got.get(k), want.get(k)))
        got_specs = inv.get("spec_pins", {})
        for k in sorted(set(want_specs) | set(got_specs)):
            if got_specs.get(k) != want_specs.get(k):
                problems.append("reference/inventory.json: spec_pins.%s %r, SOURCES.md gives %r (run Invoke-Build Inventory)" % (k, got_specs.get(k), want_specs.get(k)))
        # The pinned spec file itself must hash to the pin.
        import hashlib
        for k, (ver, sha, _) in spec_pins(sources).items():
            local = os.path.join(root, "reference", "upstream", "hub", "docs.docker.com-hub-latest.yaml") if k == "hub_api" else None
            if local and os.path.exists(local):
                with open(local, "rb") as f:
                    got_sha = hashlib.sha256(f.read()).hexdigest()
                if got_sha != sha:
                    problems.append("%s: sha256 %s, SOURCES.md pins %s @ sha256 %s" % (os.path.relpath(local, root).replace(os.sep, "/"), got_sha, ver, sha))
    cg_path = os.path.join(root, "internal", "provider", "contract_gen.go")
    if os.path.exists(cg_path):
        with open(cg_path, encoding="utf-8") as f:
            body = f.read()
        m = re.search(r"var contractPins = map\[string\]string\{(.*?)\n\}", body, re.S)
        got = dict(re.findall(r"\"(\w+)\":\s*\"([^\"]*)\"", m.group(1))) if m else {}
        for k in sorted(set(want) | set(got)):
            if got.get(k) != want.get(k):
                problems.append("internal/provider/contract_gen.go: contractPins[%s] %r, SOURCES.md gives %r (run Invoke-Build Inventory, ContractGen)" % (k, got.get(k), want.get(k)))
    return problems


def main(argv):
    root = argv[1] if len(argv) > 1 else ROOT
    try:
        problems = check(root)
        pins = sources_pins(os.path.join(root, "reference", "SOURCES.md"))
        pins.update(spec_pins(os.path.join(root, "reference", "SOURCES.md")))
    except (PinError, OSError) as e:
        print("ERR %s" % e)
        return 2
    for p in problems:
        print("MISMATCH " + p)
    if problems:
        print("PinCheck: %d pin(s) differ from reference/SOURCES.md" % len(problems))
        return 1
    print("PinCheck: %d pins, %d files scanned, %d files checked for upstream citations, every pinned version, hash and citation agrees with reference/SOURCES.md"
          % (len(pins), len(scan_files(root)), len(citation_files(root))))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
