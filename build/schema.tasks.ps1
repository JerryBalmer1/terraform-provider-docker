# SchemaCompat (v1-hardening Lane C): the schema freeze gate. Dot-sourced by terraform-provider-docker.build.ps1, so it
# shares that script's variables and helpers ($GoExe). In the default task; needs no harness and no network.
#
# reference/schema/vX.Y.Z.json is the normalized provider schema of a released tag (resources, data sources, ephemeral
# resources, actions, list resources, resource identities, functions and the provider block, with attributes and nested
# blocks: type, required / optional / computed, sensitive, write_only, deprecated). tools/schemadump compares the working
# tree with the newest one (by semver of the file name) and fails on a breaking change: a removed type or attribute, a
# changed type, optional made required, a new required attribute, computed / write-only / sensitive removed. Additions
# pass. An intended break goes in reference/schema/accepted-breaks.json as {"id": "<kind>.<name>.<attr path>:<break kind>",
# "reason": "..."} (the reason is required); every run prints each accepted break with its reason.
#
# To save the schema of a new release (after tagging, before the next release is cut): check out the tag in a detached
# worktree, copy tools/schemadump/{dump,compare,main}.go into it and run
#   go run ./tools/schemadump -dump -version <x.y.z> -out <repo>/reference/schema/v<x.y.z>.json
# then remove the entries of accepted-breaks.json that the new baseline makes stale (the run lists them).

# Synopsis: Schema freeze gate: the working tree's provider schema vs the newest release schema in reference/schema; fails on a breaking change not listed, with a reason, in reference/schema/accepted-breaks.json (go run ./tools/schemadump -compat).
task SchemaCompat {
    requires -Variable GoExe
    exec { & $GoExe run ./tools/schemadump -compat -dir (Join-Path $BuildRoot 'reference/schema') } -ErrorMessage 'SchemaCompat: breaking schema change since the last release (fix it, or accept it with a reason in reference/schema/accepted-breaks.json)'
}
