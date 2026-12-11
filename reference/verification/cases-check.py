#!/usr/bin/env python3
"""CasesCheck: gate for kreuzwerker-changelog-cases.csv.

Usage (from the repo root): Invoke-Build CasesCheck
  or: python reference/verification/cases-check.py [<repo_root>]

Fails when
  1. a row has a blank 'mine: handled?' cell (needs-test is allowed, blank is not);
  2. a 'yes' row names no Test function, or names one that is not declared as
     `func <Name>(` in internal/provider/*_test.go (names inside '(row ...)' ids are ignored);
  3. kreuzwerker-changelog-cases.md differs (CRs ignored) from a fresh rendering of the CSV,
     made by running the markdown half of build-matrix.py into a scratch folder.
Always prints the counts by version line and answer.
"""
import contextlib, csv, glob, io, os, re, sys, tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(sys.argv[1]) if len(sys.argv) > 1 else os.path.dirname(os.path.dirname(HERE))
VER = os.path.join(ROOT, "reference", "verification")
CSV = os.path.join(VER, "kreuzwerker-changelog-cases.csv")
MD = os.path.join(VER, "kreuzwerker-changelog-cases.md")

with open(CSV, newline="", encoding="utf-8") as f:
    rows = list(csv.reader(f))
hdr, body = rows[0], rows[1:]
ANS = 5

decl = set()
for p in glob.glob(os.path.join(ROOT, "internal", "provider", "*_test.go")):
    with open(p, encoding="utf-8") as f:
        decl.update(re.findall(r"^func (Test[A-Za-z0-9_]*)\(", f.read(), re.M))

errs = []
counts = {}
for r in body:
    rid = r[7] if len(r) > 7 else r[0]
    ans = r[ANS].strip().lower()
    major = r[0].split(".")[0]
    counts.setdefault(major, {}).setdefault(ans or "BLANK", 0)
    counts[major][ans or "BLANK"] += 1
    if not ans:
        errs.append(f"blank answer: {rid}")
    elif ans == "yes":
        note = re.sub(r"\(row [^)]*\)", "", r[6])
        names = [n for n in re.findall(r"\bTest[A-Za-z0-9_]*\b", note) if n not in ("Test", "TestAcc")]
        if not names:
            errs.append(f"yes row names no Test function: {rid}")
        for n in names:
            if n not in decl:
                errs.append(f"yes row names a test that does not exist: {rid}: {n}")

# markdown staleness: render the markdown half of build-matrix.py from a scratch copy
with open(os.path.join(VER, "build-matrix.py"), encoding="utf-8") as f:
    src = f.read()
i = src.index("# ---- Markdown renderings")
with tempfile.TemporaryDirectory() as tmp:
    for n in ("capability-matrix.csv", "kreuzwerker-changelog-cases.csv", "kreuzwerker-open-prs.csv"):
        with open(os.path.join(VER, n), "rb") as a, open(os.path.join(tmp, n), "wb") as b:
            b.write(a.read())
    g = {"os": os, "csv": csv, "re": re, "out": tmp, "__name__": "cases_check_render"}
    with contextlib.redirect_stdout(io.StringIO()):
        exec(compile(src[i:], "build-matrix.py(markdown half)", "exec"), g)
    with open(os.path.join(tmp, "kreuzwerker-changelog-cases.md"), "rb") as f:
        fresh = f.read().replace(b"\r", b"")
with open(MD, "rb") as f:
    cur = f.read().replace(b"\r", b"")
if fresh != cur:
    errs.append("kreuzwerker-changelog-cases.md is stale against the CSV: run python reference/verification/build-matrix.py")

cols = ["yes", "no", "n-a", "needs-test", "BLANK"]
print(f"{'version':<8}" + "".join(f"{c:>12}" for c in cols) + f"{'total':>8}")
tot = dict.fromkeys(cols, 0)
for m, c in counts.items():
    print(f"{m + '.x':<8}" + "".join(f"{c.get(k, 0):>12}" for k in cols) + f"{sum(c.values()):>8}")
    for k in cols: tot[k] += c.get(k, 0)
print(f"{'all':<8}" + "".join(f"{tot[k]:>12}" for k in cols) + f"{len(body):>8}")
other = {a for c in counts.values() for a in c} - set(cols)
if other:
    print("other answers:", ", ".join(sorted(other)))
if errs:
    print(f"\nCasesCheck FAILED ({len(errs)}):")
    for e in errs: print("  " + e)
    sys.exit(1)
print("\nCasesCheck ok")
