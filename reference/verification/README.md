# reference/verification

Does the provider do what it says, and what proved it. Status view: [VERIFICATION.md](../../VERIFICATION.md) at the
repo root (generated).

| File | Owner | What it is |
|---|---|---|
| `results/<area>.csv` | whoever ran the check | **Source of truth for status.** One row per matrix row: `status`, `check`, `environment`, `provider_commit`, `checked_at`, `note`. Rules are in the header of `verification.py`. |
| `capability-matrix.csv` / `.md` | `build-matrix.py` | The "does it do this?" sheet. Type rows come from both repos' `docs/` folders; the other rows are the `HAND` list in the script. |
| `kreuzwerker-changelog-cases.csv` / `.md` | `build-matrix.py` | Every Feat and Fix in kreuzwerker's CHANGELOG.md, dependency bumps removed. |
| `kreuzwerker-open-prs.csv` / `.md` | by hand / `build-matrix.py` | Their open pull requests as pasted on 2026-12-07. |
| `verify-list.md` | by hand | First-pass notes on what to prove and in what order. |
| `sources-links.md` | by hand | Where the latest upstream information and the issue trackers live. |
| `AGENT-PROMPT.md` | by hand | The prompt for one verification lane. |
| `build-matrix.py`, `verification.py` | | The two generators. |
| `cases-check.py` | | `Invoke-Build CasesCheck`: blank answers, missing Test names in yes rows, stale cases .md. |

```powershell
Invoke-Build Verification        # rebuild the matrix (needs the kreuzwerker clone in temp/), seed results/, validate, write VERIFICATION.md
Invoke-Build VerificationCheck   # fail on an invalid results row or a stale VERIFICATION.md; writes nothing
```

`build-matrix.py` needs `temp/terraform-provider-docker` (git-ignored clone of kreuzwerker/terraform-provider-docker).
Without it `Verification` keeps the existing matrix and only rebuilds the status.

Status words in the matrix (claims): `yes`, `no`, `partial`, `unverified`, `n/a`. Status words in `results/`
(evidence): empty, `pass`, `fail`, `blocked`, `not-applicable`.

Compared on 2026-12-07: this repo at v0.1.1 against kreuzwerker at `v4.7.0-8-gb95de4b`. Their open issues were read
from a stored copy of the issues page dated 2026-09-17, so issue numbers in the matrix may have closed since.
