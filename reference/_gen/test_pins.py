"""Tests of the citation check in pins.py. Run: python -I -m unittest discover -s reference/_gen -p test_pins.py
Stdlib only; builds a throw-away repo root with one cited file and the real pins of reference/SOURCES.md."""
import json, os, sys, tempfile, unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import pins as P

PINS = P.sources_pins()
COMPOSE, COMPOSE_GO, CLI, BUILDX = (PINS[k][0] for k in ("compose_cli", "compose_go", "docker_cli", "buildx"))


def run(text, allow=None, name="internal/provider/x.go"):
    with tempfile.TemporaryDirectory() as root:
        path = os.path.join(root, *name.split("/"))
        os.makedirs(os.path.dirname(path))
        with open(path, "w", encoding="utf-8", newline="") as f:
            f.write(text)
        if allow is not None:
            os.makedirs(os.path.join(root, "reference", "_gen"))
            with open(os.path.join(root, P.STALE_CITATIONS), "w", encoding="utf-8") as f:
                json.dump({"accepted": allow}, f)
        return P.check_citations(root, PINS)


class CitationCheck(unittest.TestCase):
    def test_current_tags_pass(self):
        t = "// compose %s pkg/compose/create.go:1\n// compose-go %s a.go:2, docker/cli %s b.go:3, buildx %s c.go:4\n" % (COMPOSE, COMPOSE_GO, CLI, BUILDX)
        self.assertEqual(run(t), [])

    def test_stale_tag_fails_per_project(self):
        for text in ("// compose v5.7.1 pkg/compose/create.go:612", "// docker compose v5.7.0 x.go:1", "// compose-go v2.16.2 types.go:103",
                     "// docker/cli v29.9.3 cli/command/service/opts.go:630", "// moby docker-v29.9.3 daemon/cluster/services.go:1",
                     "// buildx v0.38.2 driver/cloud/create.go:1", "// moby api/v1." + "56.1 x", "// buildkit dockerfile/1." + "28.0 x"):
            self.assertEqual(len(run(text + "\n")), 1, text)

    def test_json_reason_and_line_break(self):
        self.assertEqual(len(run('{"skip": "(compose v5.7.0 pkg/compose/model.go:1)"}', name="reference/_gen/fieldmap.d/K.json")), 1)
        self.assertEqual(len(run("// docker compose\n// v5.7.1 implements it\n")), 1)

    def test_no_false_positives(self):
        t = ("// Compose v5.3.0 introduced pre_start; since v5.7 and v5.7.1 it rejects it\n"
             "// moby client v0.6.2 and moby/moby/api v1.56.1 (go.mod), buildkit v0.34.2, kreuzwerker v2.18.0-398\n"
             '// "compose": "v5.1.4", compose-go/v2 v2.16.2\n')
        self.assertEqual(run(t), [])

    def test_prefix_of_the_pin_is_not_stale(self):
        major_minor = ".".join(BUILDX.split(".")[:2])
        self.assertEqual(run("// buildx %s resolves it\n" % major_minor), [])

    def test_allow_entry(self):
        t = "// compose v5.7.1 writes them in Go map order\n"
        ok = [{"file": "internal/provider/x.go", "match": "compose v5.7.1 writes them", "reason": "sorted since v5.8"}]
        self.assertEqual(run(t, ok), [])
        self.assertEqual(len(run(t, [dict(ok[0], file="internal/provider/y.go")])), 2)  # not matched: the citation and the unused entry
        self.assertEqual(len(run("// nothing\n", ok)), 1)  # unused entry
        self.assertEqual(len(run(t, [{"file": "internal/provider/x.go", "match": "compose v5.7.1"}])), 1)  # no reason


if __name__ == "__main__":
    unittest.main()
