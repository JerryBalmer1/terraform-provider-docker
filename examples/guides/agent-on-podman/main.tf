# An AI agent setup on one Docker-compatible host (tested on Podman), built and run with this provider only:
#
#   agent-net  (internal, no route out)   agent  <->  router
#   tools-net                             router  <->  mcp-server
#
# The agent container holds the Claude Code CLI and its configuration, and can reach the MCP server only through the
# router. No API key, login or token is configured anywhere; the example proves the plumbing, not a model call.

terraform {
  required_providers {
    docker = {
      source = "JerryBalmer1/docker"
    }
  }
}

variable "name_prefix" {
  type        = string
  description = "Prefix of every object name, so two copies can run on one host."
  default     = "agent-on-podman"
}

locals {
  labels     = { "example" = "agent-on-podman" }
  agent_uid  = 10001
  agent_home = "/home/agent"
  # The files that configure the CLI, placed into the agent container at create time.
  config = {
    settings = { source = "${path.module}/config/settings.json", path = "${local.agent_home}/.claude/settings.json" }
    mcp      = { source = "${path.module}/config/mcp.json", path = "${local.agent_home}/workspace/.mcp.json" }
    skill    = { source = "${path.module}/config/skills/podman-probe/SKILL.md", path = "${local.agent_home}/.claude/skills/podman-probe/SKILL.md" }
    memory   = { source = "${path.module}/config/CLAUDE.md", path = "${local.agent_home}/.claude/CLAUDE.md" }
  }
}

# --- networks ---------------------------------------------------------------------------------------------------------

# Internal: containers on it have no route to anything outside it.
resource "docker_network" "agent_net" {
  name     = "${var.name_prefix}-agent-net"
  internal = true
  labels   = local.labels
}

resource "docker_network" "tools_net" {
  name   = "${var.name_prefix}-tools-net"
  labels = local.labels
}

# --- images, built on the host from the folders next to this file -------------------------------------------------------

resource "docker_image" "agent" {
  name = "${var.name_prefix}-agent:latest"
  build {
    context = "${path.module}/agent"
    labels  = local.labels
  }
}

resource "docker_image" "mcp_server" {
  name = "${var.name_prefix}-mcp-server:latest"
  build {
    context = "${path.module}/mcp-server"
    labels  = local.labels
  }
}

resource "docker_image" "router" {
  name = "${var.name_prefix}-router:latest"
  build {
    context = "${path.module}/router"
    labels  = local.labels
  }
}

# --- containers --------------------------------------------------------------------------------------------------------

resource "docker_container" "mcp_server" {
  name   = "${var.name_prefix}-mcp-server"
  image  = docker_image.mcp_server.id
  labels = local.labels
  wait   = true

  networks = {
    (docker_network.tools_net.name) = { aliases = ["mcp-server"] }
  }
}

# A plain reverse proxy. nginx resolves "mcp-server" when it starts, so the MCP server is created first.
resource "docker_container" "router" {
  name       = "${var.name_prefix}-router"
  image      = docker_image.router.id
  labels     = local.labels
  wait       = true
  depends_on = [docker_container.mcp_server]

  networks = {
    (docker_network.agent_net.name) = { aliases = ["router"] }
    (docker_network.tools_net.name) = {}
  }
}

resource "docker_container" "agent" {
  name         = "${var.name_prefix}-agent"
  image        = docker_image.agent.id
  labels       = local.labels
  user         = "agent"
  working_dir  = "${local.agent_home}/workspace"
  command      = ["sleep", "infinity"]
  cap_drop     = ["ALL"]
  security_opt = ["no-new-privileges:true"]
  wait         = true
  depends_on   = [docker_container.router]

  networks = {
    (docker_network.agent_net.name) = { aliases = ["agent"] }
  }

  dynamic "files" {
    for_each = local.config
    content {
      path    = files.value.path
      content = file(files.value.source)
      uid     = local.agent_uid
      gid     = local.agent_uid
      mode    = "0644"
    }
  }
}

# --- outputs -----------------------------------------------------------------------------------------------------------

# sha256 of each configuration file as uploaded; the test compares them with what is in the container.
output "config_sha256" {
  value = { for k, v in local.config : k => filesha256(v.source) }
}

output "config_paths" {
  value = { for k, v in local.config : k => v.path }
}

output "container_names" {
  value = {
    agent      = docker_container.agent.name
    router     = docker_container.router.name
    mcp_server = docker_container.mcp_server.name
  }
}

output "network_names" {
  value = {
    agent_net = docker_network.agent_net.name
    tools_net = docker_network.tools_net.name
  }
}

output "image_names" {
  value = {
    agent      = docker_image.agent.name
    router     = docker_image.router.name
    mcp_server = docker_image.mcp_server.name
  }
}
