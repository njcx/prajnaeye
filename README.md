# prajnaeye

一个用 Go 编写的终端 AI Agent 基础框架。零第三方依赖，只使用标准库。

![PrajnaEye 项目展示](docs/images/prajnaeye.png)

## 能力总览

| 能力 | 说明 |
|---|---|
| 多模型适配 | OpenAI Chat Completions（含 DeepSeek / Qwen / Ollama / vLLM / OpenRouter 等兼容端点）与 Anthropic Messages，统一为内部 `llm.Message`/`ContentBlock` 模型 |
| 流式输出 | 两个适配器均走 SSE 流式，支持文本增量与推理增量回调 |
| 扩展思考 | Anthropic `thinking` 块（含 signature 回传），OpenAI `reasoning_content` |
| 内置工具 | `bash`、`read_file`、`write_file`、`edit_file`、`list_dir`、`glob`、`grep`、`todo_write` |
| 并行工具 | 同一轮多个工具调用并发执行，结果按模型请求顺序回填 |
| AGENT.md 记忆 | 全局 + 祖先目录 + 工作目录分层加载，注入系统提示词 |
| Skills | 基于 `SKILL.md` 的按需加载技能，`skill` 工具支持 list/activate/deactivate/read |
| MCP | 支持 stdio、Streamable HTTP 和旧版 SSE 的 JSON-RPC 客户端，自动 `initialize` → `tools/list` → 工具桥接为 `mcp__<server>__<tool>` |
| 上下文压缩 | 超过阈值时保留首尾、把中间轮次摘要化 |
| 会话持久化 | `.prajnaeye/session.json` 原子写入，`--resume` 恢复 |
| 安全护栏 | bash 工作目录限制、路径逃逸校验、破坏性命令黑名单、超时杀进程组 |

## 快速开始

```bash
make build          # 编译到 ./prajnaeye
# 或: go build -o prajnaeye ./cmd/prajnaeye

# OpenAI / 兼容端点
export OPENAI_API_KEY=sk-...
./prajnaeye

# DeepSeek
export DEEPSEEK_API_KEY=sk-...
export PRAJNAEYE_BASE_URL=https://api.deepseek.com/v1
export PRAJNAEYE_MODEL=deepseek-chat
./prajnaeye

# Anthropic
export ANTHROPIC_API_KEY=sk-ant-...
./prajnaeye --provider anthropic --model claude-sonnet-4-5

# 单次执行
./prajnaeye -p "给 internal/tools 增加一个 wc 工具并补测试"
```

## 命令行参数

```
-p            单次执行提示词后退出
--model       覆盖模型
--provider    openai | anthropic
--base-url    覆盖端点
--config      指定配置文件
-C            工作目录
--session     会话文件路径
--resume      恢复上次会话
--no-mcp      跳过 MCP
--no-skills   跳过 Skills
--thinking    输出推理过程
--show-tools  显示工具调用（默认 true）
-v            详细工具输出
```

交互模式下可用 `/help`、`/tools`、`/skills`、`/memory`、`/usage`、`/clear`、`/exit`。

## 目录结构

```
cmd/prajnaeye/main.go         入口
internal/llm/                 协议适配层
  types.go                    统一 Message / ContentBlock / ToolDef
  stream.go                   SSE 解析 + 重试客户端
  openai.go                   Chat Completions 适配器
  anthropic.go                Messages 适配器
internal/tools/               能力层
  registry.go                 工具注册与调用
  fs.go list.go grep.go       文件系统工具
  exec.go proc_unix.go        bash 执行与超时
  todo.go                     任务清单
internal/memory/memory.go     AGENT.md 分层加载
internal/skills/              SKILL.md 发现与激活
internal/mcp/                 MCP 客户端与工具桥接
internal/agent/               编排层
  loop.go                     主循环、并行工具、压缩
  prompt.go                   系统提示词组装
  session.go                  会话持久化
internal/app/app.go           装配
internal/cli/                 REPL 与渲染
internal/config/config.go     配置与环境变量
```

## 配置

配置按以下顺序查找，命中第一个即停止：

1. `--config` 指定路径
2. `./prajnaeye.json`
3. `./.prajnaeye/config.json`
4. `~/Library/Application Support/prajnaeye/config.json`（macOS）
5. `~/.prajnaeye/config.json`

环境变量：`PRAJNAEYE_API_KEY`、`PRAJNAEYE_MODEL`、`PRAJNAEYE_BASE_URL`、`PRAJNAEYE_PROVIDER`、`PRAJNAEYE_MAX_TOKENS`、`PRAJNAEYE_TEMPERATURE`、`PRAJNAEYE_MAX_TURNS`，以及各厂商标准变量 `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`、`DEEPSEEK_API_KEY`。

## Web 工具

- `web_fetch`（WebFetch）默认关闭；将 `tools.enable_web_fetch` 设为 `true` 启用。仅抓取公网 HTTP(S) URL，不支持本机、私有网络或内网地址。
- `web_search`（WebSearch）使用 Brave Search。设置环境变量 `BRAVE_SEARCH_API_KEY` 后可用，除非将 `tools.enable_web_search` 显式设为 `false`。不使用搜索时无需设置密钥，也不要把密钥写入样例配置。

## MCP 配置示例

[MCP 配置样例](examples/mcp/prajnaeye.mcp.example.json) 可以独立使用，无需合并或修改日常配置。先编译程序并通过环境变量设置模型凭据（见「快速开始」），然后在项目根目录运行（需要 `python3`）：

```bash
./prajnaeye --config examples/mcp/prajnaeye.mcp.example.json
```

脚本路径相对于启动目录。输入 `/tools` 可查看 `mcp__weather__current_weather` 和 `mcp__docker__list_containers`。天气工具按经纬度查询 Open-Meteo，需要联网；Docker 工具只列出容器（包括已停止的），需要 Docker CLI 和 daemon 访问权限。不需要的条目可在样例副本中设为 `"disabled": true`。

远程条目默认禁用；若要连接自己的远程 MCP 服务，在样例副本中替换 URL、设置所需环境变量，再移除 `"disabled"` 或设为 `false`。

| `transport` | 配置与行为 |
|---|---|
| `stdio`（默认，可省略） | 通过 `command` 启动本地子进程，经 stdin/stdout 交换 JSON-RPC。可用 `args`、`env`（`KEY=VALUE` 列表）和 `dir` 配置进程。 |
| `streamable-http` | 必填 `name` 和 `url`。`url` 指向 MCP HTTP 端点（如 `https://mcp.example.com/mcp`）；客户端向该端点发送 POST，接受 JSON 或 SSE 响应。 |
| `sse`（旧版） | 必填 `name` 和 `url`。`url` 指向 SSE GET 端点（如 `https://mcp.example.com/sse`）；服务端通过 `endpoint` 事件公布同源 POST 地址，响应通过原 SSE 连接返回。 |

Streamable HTTP 的 POST 响应可以使用 SSE，但它不是旧版 `sse` 传输。请按服务端协议显式选择远程传输类型。

远程连接要求 HTTPS（仅 `localhost` 或回环 IP 可用 HTTP），不会跟随重定向。可选的 `headers` 支持 `${MCP_TOKEN}` 形式的环境变量引用；未设置被引用的变量时，连接会失败。不要将真实令牌写入样例或提交到仓库。协议头由客户端管理，不要在 `headers` 中配置 `Accept`、`Content-Type`、`Mcp-Session-Id` 或 `Mcp-Protocol-Version`。

`startup_timeout_seconds` 控制初始化超时，默认 30 秒。启动后可用 `/tools` 查看工具，默认命名为 `mcp__<server>__<tool>`。单个 server 启动失败只打印警告，不影响其余工具。

## AGENT.md 记忆层级

```
~/.config/prajnaeye/AGENT.md   全局
/Users/njcx/AGENT.md            祖先
/Users/njcx/proj/AGENT.md       项目
/Users/njcx/proj/sub/AGENT.md   更具体
```

支持文件名 `AGENT.md`、`agent.md`、`CLAUDE.md`、`PRAJNAEYE.md`，总预算由 `memory.token_budget` 控制。

## Skills 格式

```
.prajnaeye/skills/<name>/SKILL.md
```

```markdown
---
name: code-review
description: Structured code review for Go changes
when_to_use: when the user asks for a review
---

技能正文，激活后注入系统提示词。
```

默认搜索 `.prajnaeye/skills`、`skills`、`~/.config/prajnaeye/skills`、`~/.prajnaeye/skills`。

## 扩展点

实现 `tools.Tool` 即可新增能力：

```go
type Tool interface {
    Name() string
    Description() string
    Schema() map[string]any
    Run(ctx context.Context, args json.RawMessage) (Result, error)
}
```

实现 `llm.Provider` 即可接入新模型后端：

```go
type Provider interface {
    Name() string
    Model() string
    Stream(ctx context.Context, req *Request, onDelta StreamHandler) (*Response, error)
}
```

## 验证

```bash
go build ./... && go vet ./... && go test ./...
```

## 可运行样板

- `skills/python-json-inspect/`：读取 JSON 并列出顶层字段。
- `skills/python-csv-summary/`：读取 CSV 并统计行数。
- `examples/mcp/`：天气和 Docker 容器列表。参见「MCP 配置示例」独立启动；也可在项目根目录运行 `python3 -B examples/mcp/smoke.py`，用替身检查 MCP 协议及工具返回值，不访问天气 API 或 Docker daemon。

核心工具默认使用 Claude Code 风格名称：`Bash`、`Read`、`Write`、`Edit`、`Glob`、`Grep`、`Skill`、`TodoWrite`。旧名称仍可调用；这不是完整工具或权限兼容。
