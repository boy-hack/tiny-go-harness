"""Harbor installed-agent adapter for tiny-go-harness.

Usage:
    harbor run -p path/to/task.toml -m openai/gpt-5 \
      --agent-import-path bench.harbor.tiny_harness_agent:TinyHarnessAgent

The adapter uploads a precompiled Linux tiny-agent binary into the Harbor
environment and runs it non-interactively inside the Terminal-Bench container.
"""

from __future__ import annotations

import os
import shlex
from pathlib import Path

from harbor.agents.installed.base import BaseInstalledAgent, with_prompt_template
from harbor.environments.base import BaseEnvironment
from harbor.models.agent.context import AgentContext

_REPO_ROOT = Path(__file__).resolve().parents[2]
_DEFAULT_BINARY = _REPO_ROOT / "examples" / "tbench" / "bin" / "tiny-agent"
_CONTAINER_BINARY = "/usr/local/bin/tiny-agent"

_ENDPOINT_ENV = "TINY_HARNESS_BASE_URL"
_DEFAULT_ENDPOINT = "http://host.docker.internal:3425/v1"


class TinyHarnessAgent(BaseInstalledAgent):
    """Run tiny-go-harness as a Harbor installed agent."""

    @staticmethod
    def name() -> str:
        return "tiny-go-harness"

    def get_version_command(self) -> str | None:
        return None

    async def install(self, environment: BaseEnvironment) -> None:
        install_command = os.environ.get("TINY_HARNESS_INSTALL_COMMAND")
        if install_command:
            await self.exec_as_agent(environment, command=install_command)
            return

        binary_path = Path(os.environ.get("TINY_HARNESS_BINARY", _DEFAULT_BINARY))
        if not binary_path.exists():
            msg = (
                "tiny-agent binary not found. Build it first with "
                "`GOOS=linux GOARCH=amd64 go build -o examples/tbench/bin/tiny-agent ./examples/tbench`, "
                "or set TINY_HARNESS_BINARY=/path/to/tiny-agent, or set "
                "TINY_HARNESS_INSTALL_COMMAND to a command that installs it inside "
                "the Harbor environment."
            )
            raise RuntimeError(msg)

        await self.exec_as_root(environment, command="mkdir -p /usr/local/bin")
        await environment.upload_file(binary_path, _CONTAINER_BINARY)
        await self.exec_as_root(environment, command=f"chmod 755 {_CONTAINER_BINARY}")

    @with_prompt_template
    async def run(
        self,
        instruction: str,
        environment: BaseEnvironment,
        context: AgentContext,
    ) -> None:
        prompt = shlex.quote(instruction)
        endpoint = os.environ.get(_ENDPOINT_ENV, _DEFAULT_ENDPOINT)
        workdir = getattr(getattr(environment, "task_env_config", None), "workdir", None)
        if not workdir:
            result = await environment.exec("pwd")
            workdir = (result.stdout or "/").strip()
        await self.exec_as_agent(
            environment,
            command=(
                "mkdir -p /logs/agent && "
                f"{_CONTAINER_BINARY} --instruction {prompt} "
                f"--base-url {shlex.quote(endpoint)} "
                f"--workdir {shlex.quote(workdir)} --log /logs/agent/tiny-agent.log "
                "2>&1 | tee /logs/agent/tiny-agent.stdout.log"
            ),
        )

    def populate_context_post_run(self, context: AgentContext) -> None:
        log_path = Path("/logs/agent/tiny-agent.log")
        if not log_path.exists():
            return

        content = log_path.read_text(encoding="utf-8", errors="replace")
        if hasattr(context, "output"):
            context.output = content
        elif hasattr(context, "result"):
            context.result = content
