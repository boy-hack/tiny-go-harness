# Terminal-Bench adapter

This directory connects `tiny-go-harness` to [Harbor](https://github.com/laude-institute/harbor) as a custom agent for [Terminal-Bench](https://github.com/laude-institute/terminal-bench).

## How it works

Each Terminal-Bench task runs in a Linux container. Harbor starts the container, injects the `instruction`, and grades the agent output after the run. This adapter:

1. Uploads a prebuilt `tiny-agent` Linux binary into the container.
2. Runs `tiny-agent --instruction <task instruction>` inside the container. The process calls the model endpoint and runs the harness loop.
3. Writes the final output to `/logs/agent/tiny-agent.log` for Harbor to read back.

## Requirements

- Docker Desktop, or Docker on Linux with `--add-host host.docker.internal:host-gateway`.
- The Harbor CLI.
- An OpenAI-compatible model endpoint reachable from inside the container. The default is `http://host.docker.internal:3425/v1`, which maps to `http://127.0.0.1:3425/v1` on the host.

## Steps

1. Cross-compile the Linux binary:

   ```sh
   GOOS=linux GOARCH=amd64 go build -o examples/tbench/bin/tiny-agent ./examples/tbench
   ```

2. Prepare a Terminal-Bench task. `task.toml` must contain an `instruction` field.

3. Run the evaluation:

   ```sh
   harbor run -p path/to/task.toml -m openai/gpt-5 \
     --agent-import-path bench.harbor.tiny_harness_agent:TinyHarnessAgent
   ```

   Replace `bench` with the Python package name of this repository on your machine, or pass the file path directly to `--agent-import-path`.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `TINY_HARNESS_BASE_URL` | `http://host.docker.internal:3425/v1` | Model endpoint as seen from inside the container |
| `TINY_HARNESS_API_KEY` | `local` | API key |
| `TINY_HARNESS_MODEL` | `group/free` | Model name |
| `TINY_HARNESS_BINARY` | `examples/tbench/bin/tiny-agent` | Prebuilt binary path on the host |
| `TINY_HARNESS_INSTALL_COMMAND` | empty | When set, skip the binary upload and run this command inside the container |

## Notes

- This adapter does not replace Terminal-Bench container orchestration. The official runner still grades the result.
- On a Linux host the container cannot reach `host.docker.internal` by default. Pass `--add-host host.docker.internal:host-gateway` to Harbor, or set `TINY_HARNESS_BASE_URL` to the host gateway IP, for example `http://172.17.0.1:3425/v1`.
