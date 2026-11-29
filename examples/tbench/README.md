# Terminal-Bench adapter

本目录把 `tiny-go-harness` 作为 [Terminal-Bench](https://github.com/laude-institute/terminal-bench) 的自定义 agent 接入 [Harbor](https://github.com/laude-institute/harbor) 评测框架。

## 工作原理

Terminal-Bench 的每道题运行在 Linux 容器里，Harbor 负责拉起容器、注入 `instruction`，并在结束后读取 agent 输出做判分。本适配器：

1. 把预编译的 `tiny-agent` Linux 二进制上传进容器；
2. 在容器内运行 `tiny-agent --instruction <题目指令>`，经模型端点执行 harness agent 循环；
3. 把最终输出写入 `/logs/agent/tiny-agent.log`，由 Harbor 回读。

## 前置条件

- Docker Desktop（或 Linux 上的 Docker + `--add-host host.docker.internal:host-gateway`）
- 已安装 Harbor CLI
- 一个容器内可访问的 OpenAI 兼容模型端点（默认 `http://host.docker.internal:3425/v1`，对应宿主机的 `http://127.0.0.1:3425/v1`）

## 步骤

1. 交叉编译 Linux 二进制：

   ```sh
   GOOS=linux GOARCH=amd64 go build -o examples/tbench/bin/tiny-agent ./examples/tbench
   ```

2. 准备一道 Terminal-Bench 任务（`task.toml` 含 `instruction` 字段）。

3. 运行评测：

   ```sh
   harbor run -p path/to/task.toml -m openai/gpt-5 \
     --agent-import-path bench.harbor.tiny_harness_agent:TinyHarnessAgent
   ```

   将 `bench` 换成本仓库在你机器上的 Python 包名，或直接给 `--agent-import-path` 传本文件路径。

## 配置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TINY_HARNESS_BASE_URL` | `http://host.docker.internal:3425/v1` | 容器内访问宿主模型端点的地址 |
| `TINY_HARNESS_API_KEY` | `local` | API Key |
| `TINY_HARNESS_MODEL` | `group/free` | 模型名 |
| `TINY_HARNESS_BINARY` | `examples/tbench/bin/tiny-agent` | 宿主机上的预编译二进制路径 |
| `TINY_HARNESS_INSTALL_COMMAND` | 空 | 若提供，跳过二进制上传，直接在容器内执行该命令安装 |

## 注意

- 该适配器不重写 Terminal-Bench 的容器编排，判分仍由官方 runner 完成。
- 在 Linux 宿主上，容器默认无法访问 `host.docker.internal`，需要运行 Harbor 时加 `--add-host host.docker.internal:host-gateway`，或把 `TINY_HARNESS_BASE_URL` 指向宿主网关 IP（如 `http://172.17.0.1:3425/v1`）。
