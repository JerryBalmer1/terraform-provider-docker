# Contributing

## Prerequisites

- Go, at the version on the `go` line of [go.mod](go.mod).
- PowerShell 7 (`pwsh`) and the InvokeBuild module: `Install-Module InvokeBuild -Scope CurrentUser`. Invoke-Build is
  the only entry point; there is no Makefile.
- Terraform on your PATH (tfplugindocs and the terraform-driven unit tests run it).
- Docker only for acceptance, example and pairwise runs, which use a Docker-in-Docker harness. A normal change does
  not need it.

## Commands

Run from the repository root.

```powershell
Invoke-Build          # default task: build, vet, unit tests and every generated-file and coverage check
Invoke-Build Check    # gofmt, vet, genskill -check/-strict, tfplugindocs validate
```

CI runs both. When a check says a generated file is stale, regenerate it instead of editing it:

| Task | Regenerates |
|---|---|
| `Invoke-Build Docs` | the agent skills and `README_resources.md` (GenSkill), then `docs/` with tfplugindocs |
| `Invoke-Build FieldMap` | `reference/_gen/fieldmap.json` from the specs, the provider and `reference/_gen/fieldmap.d` |
| `Invoke-Build DocCounts` | the type counts and the evidence table in `CLAUDE.md` and `README.md` |

`docs/` is generated from `templates/` and `examples/`; never hand-edit it. `Invoke-Build ?` lists every task.

The PreRelease gates (`$PreReleaseTasks` in [build/prerelease.tasks.ps1](build/prerelease.tasks.ps1)) belong to the
maintainer, not to a contributor.

## More

- [CLAUDE.md](CLAUDE.md): repository map, standing rules and every build task.
- [.claude/skills/](.claude/skills/): the agent skills (the generated ones are never hand-edited).
