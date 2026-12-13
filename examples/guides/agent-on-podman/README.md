# agent-on-podman

An AI agent sandbox built and run with this provider alone, on one Docker-compatible host. Tested on Podman 6 (rootful
and rootless) through the harness; it uses nothing Podman-specific, so it should run on Docker as well.

```
agent-net (internal, no route out)    tools-net
   agent  <----->  router  <----->  mcp-server
```

- **Three images built on the host** from the folders here: `agent` (the Claude Code CLI, installed with the native
  installer from <https://code.claude.com/docs/en/setup>, as the non-root user `agent`), `mcp-server` (a minimal MCP server
  in `mcp-server/server.py` with one harmless tool, `echo`) and `router` (an nginx reverse proxy).
- **Two networks**: `agent-net` is `internal`, so the agent has no route out; it reaches the MCP server only through the
  router. `tools-net` joins the router and the MCP server.
- **Configuration uploaded into the agent container** by the provider (`files` blocks): `settings.json`, an MCP config
  (`.mcp.json`) that names the router, one skill (`podman-probe/SKILL.md`) and a `CLAUDE.md`. The `config_sha256` output
  holds the hash of each file.

No API key, login or token is configured anywhere. The example proves the plumbing, not a model call: run `claude`
inside the container and it asks you to log in, which is yours to do.

```
terraform init && terraform apply
docker exec agent-on-podman-agent claude --version
docker exec agent-on-podman-agent curl -s -X POST http://router:8080/mcp -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
terraform destroy
```

The image builds need outbound network access (Debian packages and `claude.ai/install.sh` for the agent image).

## Test

`agent-on-podman.podman-test.ps1` applies this folder on the harness Podman node and runs eight named checks:
a (three images built, three containers running), b (`claude --version` exits 0), c (each uploaded file is present, owned by
the non-root user and matches its `config_sha256`), d (MCP `initialize` and `tools/list` through the router return the
tool), e (the MCP server and outside addresses are unreachable from the agent), f (no credential-looking environment
variables, no engine socket, non-root), g (`claude mcp list` without a login), h (empty second plan; destroy leaves nothing).

```powershell
Invoke-Build PodmanAgentTest           # the rootful Podman service
Invoke-Build PodmanAgentTestRootless   # the node's rootless service
```

Up: [README](../../../README.md) · See also: [test/harness/README.md](../../../test/harness/README.md)
