# The Claude Code CLI, installed with the native installer from https://code.claude.com/docs/en/setup
# (curl -fsSL https://claude.ai/install.sh | bash), as a non-root user. The installer needs bash and curl.
FROM docker.io/library/debian:bookworm-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends bash ca-certificates curl \
 && rm -rf /var/lib/apt/lists/*

RUN useradd --create-home --uid 10001 --shell /bin/bash agent
USER agent
ENV HOME=/home/agent
# The directories the uploaded configuration lands in belong to the agent user, not to root.
RUN mkdir -p /home/agent/.claude/skills/podman-probe /home/agent/workspace

RUN curl -fsSL https://claude.ai/install.sh | bash
ENV PATH="/home/agent/.local/bin:${PATH}"
# No background update check in a container that is replaced, not updated.
ENV DISABLE_AUTOUPDATER=1

WORKDIR /home/agent/workspace
CMD ["sleep", "infinity"]
