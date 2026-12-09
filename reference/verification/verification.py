#!/usr/bin/env python3
"""Verification status for capability-matrix.csv.

  python reference/verification/verification.py          seed results/, validate, write VERIFICATION.md
  python reference/verification/verification.py --record-case <case id> --handled yes|no|n-a|needs-test --note "..."
                                                        answer one kreuzwerker changelog case
  python reference/verification/verification.py --check  same checks, write nothing, exit 1 if anything is stale or invalid
  python reference/verification/verification.py --record <row id> --status pass --proof "<task + test>" --environment "<what it ran on>" [--note "..."]
                                                        write one row; checked_at and provider_commit are stamped by the script

Source of truth for status: results/<area>.csv, one row per matrix row, keyed by id.
  status         empty (= unverified) | pass | fail | absent | blocked | not-applicable
                 pass   = the provider does it, proven by the check
                 fail   = the provider is supposed to do it and the check shows it does not (a bug)
                 absent = the provider does not have it, and the check proves that (a gap or a decision, not a bug)
  check          the deterministic check that produced the status: an Invoke-Build task plus the test,
                 example or scenario name. Required for pass and fail.
  environment    what it ran against (harness node, Engine version, OS). Required for pass and fail.
  provider_commit  git rev-parse --short HEAD at the time of the run. Required for pass and fail.
  checked_at     ISO 8601 with offset, e.g. 2026-12-07T13:40:00-07:00. Required for every non-empty status.
  note           required for fail (what happened), blocked (what environment or account is missing)
                 and not-applicable (why).
This script only adds missing rows to results/ and never changes a filled one. Rows whose id left the
matrix are kept and reported as orphans. VERIFICATION.md (repo root) is generated; never edit it.
"""
import csv, os, re, sys
from datetime import datetime

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
RESULTS = os.path.join(HERE, "results")
CHECK = "--check" in sys.argv
COLS = ["id", "question", "status", "check", "environment", "provider_commit", "checked_at", "note"]
STATUSES = {"", "pass", "fail", "absent", "blocked", "not-applicable"}

def slug(s, n=70):
    return re.sub(r"[^a-z0-9]+", "-", s.lower()).strip("-")[:n].strip("-")

def cell(s):
    return str(s).replace("|", "\\|").replace("\n", " ").strip() or " "

# --record-case: answer one kreuzwerker changelog case (kreuzwerker-changelog-cases.csv, last column is the id).
if "--record-case" in sys.argv:
    import argparse
    ap = argparse.ArgumentParser()
    ap.add_argument("--record-case", metavar="CASE_ID", required=True)
    ap.add_argument("--handled", required=True, choices=["yes", "no", "n-a", "needs-test"])
    ap.add_argument("--note", required=True, help="yes: the test that proves it; no: what differs; n-a: why; needs-test: what to test")
    a = ap.parse_args()
    path = os.path.join(HERE, "kreuzwerker-changelog-cases.csv")
    with open(path, newline="", encoding="utf-8") as f: rs = list(csv.reader(f))
    hit = [r for r in rs[1:] if len(r) > 7 and r[7] == a.record_case]
    if not hit: sys.exit(f"no case with id {a.record_case}")
    hit[0][5], hit[0][6] = a.handled, a.note
    with open(path, "w", newline="", encoding="utf-8") as f: csv.writer(f, lineterminator="\n").writerows(rs)
    print(f"case {a.record_case}: {a.handled}")
    sys.exit(0)

# --record: write one row. The time and the commit come from the machine, never from whoever calls this.
if "--record" in sys.argv:
    import argparse, subprocess
    ap = argparse.ArgumentParser()
    ap.add_argument("--record", metavar="ROW_ID", required=True)
    ap.add_argument("--status", required=True, choices=sorted(STATUSES - {""}))
    ap.add_argument("--proof", default="", help="the check that ran: task + test name (the 'check' column)")
    ap.add_argument("--environment", default="")
    ap.add_argument("--note", default="")
    a = ap.parse_args()
    git = lambda *x: subprocess.run(["git", "-C", ROOT, *x], capture_output=True, text=True).stdout.strip()
    commit = git("rev-parse", "--short", "HEAD") + ("+dirty" if git("status", "--porcelain", "--", "internal", "main.go", "go.mod") else "")
    hit = False
    for name in sorted(os.listdir(RESULTS)):
        path = os.path.join(RESULTS, name)
        with open(path, newline="", encoding="utf-8") as f: rs = list(csv.DictReader(f))
        for d in rs:
            if d["id"] == a.record:
                d.update(status=a.status, check=a.proof, environment=a.environment, note=a.note, provider_commit=commit,
                         checked_at=datetime.now().astimezone().isoformat(timespec="seconds"))
                hit = True
        if hit:
            with open(path, "w", newline="", encoding="utf-8") as f:
                w = csv.DictWriter(f, COLS, lineterminator="\n"); w.writeheader(); w.writerows(rs)
            break
    if not hit: sys.exit(f"no row with id {a.record} in results/")

with open(os.path.join(HERE, "capability-matrix.csv"), newline="", encoding="utf-8") as f:
    rows = list(csv.reader(f))[1:]

matrix, seen = [], set()   # (area, id, question, mine, theirs)
for r in rows:
    rid = slug(r[0], 30) + "." + slug(r[1])
    if rid in seen: sys.exit(f"duplicate row id {rid}: reword one of the questions")
    seen.add(rid)
    matrix.append((r[0], rid, r[1], r[2], r[3]))
areas = []
for m in matrix:
    if m[0] not in areas: areas.append(m[0])

errors, stale, results, orphans = [], [], {}, []
os.makedirs(RESULTS, exist_ok=True)
for a in areas:
    path = os.path.join(RESULTS, slug(a) + ".csv")
    old = {}
    if os.path.exists(path):
        with open(path, newline="", encoding="utf-8") as f:
            for d in csv.DictReader(f):
                old[d["id"]] = {c: (d.get(c) or "").strip() for c in COLS}
    want = []
    for (_, rid, q, _, _) in [m for m in matrix if m[0] == a]:
        d = old.pop(rid, None) or {c: "" for c in COLS}
        d["id"], d["question"] = rid, q
        want.append(d)
    for rid, d in old.items():
        orphans.append((a, rid)); want.append(d)
    for d in want:
        st, where = d["status"], f"{os.path.basename(path)} {d['id']}"
        if st not in STATUSES: errors.append(f"{where}: status '{st}' is not one of pass, fail, absent, blocked, not-applicable"); continue
        if st:
            try:
                t = datetime.fromisoformat(d["checked_at"])
                if t.tzinfo is None: raise ValueError
                if (t - datetime.now(t.tzinfo)).total_seconds() > 300:
                    errors.append(f"{where}: checked_at {d['checked_at']} is in the future; use the real time of the run")
            except ValueError: errors.append(f"{where}: checked_at must be ISO 8601 with an offset")
        if st in ("pass", "fail", "absent"):
            for c in ("check", "environment", "provider_commit"):
                if not d[c]: errors.append(f"{where}: {st} needs {c}")
        if st in ("fail", "absent", "blocked", "not-applicable") and not d["note"]: errors.append(f"{where}: {st} needs a note")
        results[d["id"]] = d
    import io
    buf = io.StringIO(newline="")
    w = csv.DictWriter(buf, COLS, lineterminator="\n"); w.writeheader(); w.writerows(want)
    cur = open(path, encoding="utf-8", newline="").read() if os.path.exists(path) else None
    if cur != buf.getvalue():
        if CHECK: stale.append(path)
        else: open(path, "w", encoding="utf-8", newline="").write(buf.getvalue())

def count(a, st):
    return sum(1 for m in matrix if (a is None or m[0] == a) and results[m[1]]["status"] == st)
def last(a):
    ts = [results[m[1]]["checked_at"] for m in matrix if (a is None or m[0] == a) and results[m[1]]["checked_at"]]
    return max(ts) if ts else " "
def line(a, label):
    n = sum(1 for m in matrix if a is None or m[0] == a)
    return f"| {label} | {n} | {count(a,'pass')} | {count(a,'fail')} | {count(a,'absent')} | {count(a,'blocked')} | {count(a,'not-applicable')} | {count(a,'')} | {last(a)} |"

md = ["# Verification status", "",
      "<!-- generated by reference/verification/verification.py (Invoke-Build Verification) from reference/verification/results/*.csv; do not edit -->", "",
      "Every claim in the capability matrix and whether a deterministic check has proven it. A row is `pass` or `fail` only",
      "when a named check ran against a named environment at a named commit. Everything else is unverified.", "",
      "| area | rows | pass | fail | absent | blocked | not applicable | unverified | last checked |", "|---|---|---|---|---|---|---|---|---|",
      line(None, "**all**")] + [line(a, a) for a in areas] + [""]
bad = [m for m in matrix if results[m[1]]["status"] in ("fail", "absent", "blocked")]
if bad:
    md += ["## Failing, absent or blocked", "", "| status | area | does it do this? | check | note |", "|---|---|---|---|---|"]
    md += [f"| {results[m[1]]['status']} | {m[0]} | {cell(m[2])} | {cell(results[m[1]]['check'])} | {cell(results[m[1]]['note'])} |" for m in bad] + [""]
for a in areas:
    ms = [m for m in matrix if m[0] == a]
    md += ["<details>", f"<summary><b>{a}</b>: {count(a,'pass')} pass, {count(a,'fail')} fail, {count(a,'absent')} absent, {count(a,'blocked')} blocked, {count(a,'')} unverified of {len(ms)}</summary>", "",
           "| status | does it do this? | claimed | kreuzwerker | check | environment | commit | checked at | note |", "|---|---|---|---|---|---|---|---|---|"]
    for m in ms:
        d = results[m[1]]
        md.append("| " + " | ".join(cell(x) for x in [d["status"] or "unverified", m[2], m[3], m[4], d["check"], d["environment"], d["provider_commit"], d["checked_at"], d["note"]]) + " |")
    md += ["", "</details>", ""]
text = "\n".join(md)
out = os.path.join(ROOT, "VERIFICATION.md")
cur = open(out, encoding="utf-8", newline="").read() if os.path.exists(out) else None
if cur != text:
    if CHECK: stale.append(out)
    else: open(out, "w", encoding="utf-8", newline="\n").write(text)

for a, rid in orphans: print(f"ORPHAN {a}: {rid} is in results/ but no longer in the matrix")
for e in errors: print("ERR", e)
for s in stale: print("STALE", os.path.relpath(s, ROOT), "(run Invoke-Build Verification)")
n = len(matrix)
print(f"verification: {n} rows, {count(None,'pass')} pass, {count(None,'fail')} fail, {count(None,'absent')} absent, {count(None,'blocked')} blocked, {count(None,'not-applicable')} n/a, {count(None,'')} unverified")
sys.exit(1 if errors or (CHECK and stale) else 0)
