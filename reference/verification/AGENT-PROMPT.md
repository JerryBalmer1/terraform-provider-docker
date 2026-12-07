# Verification lane prompt

One session per lane. Set LANE to one file name in `reference/verification/results/` (without `.csv`).

```text
LANE: container

You are verifying one lane of reference/verification in C:\__Code\terraform-provider-docker. Read
reference/verification/README.md and the docstring of reference/verification/verification.py first. Do not read
BUILD_REPORT.md or CHANGELOG.md whole; grep them.

Job: for every row in reference/verification/results/<LANE>.csv whose status is empty, find or write a deterministic
check that proves or disproves the claim in the question column for THIS provider, run it, and record the result in
that row. The matching row in reference/verification/capability-matrix.csv has the claim, the evidence it came from
and a suggested way to verify.

Rules
1. A status comes only from the exit of a check you ran in this session. Never from reading code or docs.
2. Look for an existing check first: a TestAcc* function, an examples/**/*.tests.ps1, a pairwise config, a
   test/__manual scenario. If one proves the row, run it and cite it. If none does, write the smallest TestAcc (or
   example test) that does, next to the existing ones, following their conventions.
3. Unit checks run through Invoke-Build Test. Acceptance checks run one test at a time through
   test/harness/Invoke-E2E.ps1 -Run <name>, wrapped in build/Invoke-Logged.ps1, as CLAUDE.md allows. Read only the
   summary and the failing lines of any log.
4. If the row needs an environment the harness does not have (another Engine version, rootless, Podman, SELinux, a
   real registry account, Windows containers, a GPU, a dual-stack host), do not fake it: status blocked, note = exactly what is missing.
5. A pass needs the real thing: a fake or in-process stand-in for the daemon, registry or proxy is not a pass.
   Record blocked with what real environment is needed and name the stand-in test in the note. If the check fails, record fail with a one-line note of what happened and move on. Do not change provider code in
   internal/provider in this pass.
6. Fill the row: status (pass | fail | absent | blocked | not-applicable; fail = it is supposed to work and does
   not, absent = the provider does not have it and the check proves that), check (task + test name), environment (harness node,
   Engine version, OS), provider_commit (git rev-parse --short HEAD), checked_at (ISO 8601 with offset), note.
   Edit only results/<LANE>.csv, new test files, and nothing else under reference/.
7. Budget: stop after 12 rows that needed a new test, or when the lane has no empty rows, whichever is first.
8. Before stopping run Invoke-Build Verification, then Invoke-Build VerificationCheck, and fix any ERR line it prints.
9. Never commit, push or tag. Stage what you changed (git add) and stop.

Final report, nothing else: rows done by status, the new test names, every blocked row with what it needs, every
fail with its note, and the rows still empty.
```
