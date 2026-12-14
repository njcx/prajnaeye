# AGENT.md

本文件是 prajnaeye 的项目级记忆，会按目录层级被自动加载进系统提示词。
层级顺序：全局 `~/.config/prajnaeye/AGENT.md` → 祖先目录 → 当前工作目录，越具体越靠后、优先级越高。

## 项目约定

- 语言：Go，模块名 `github.com/njcx/prajnaeye`。
- 代码风格：标准库优先，不引入第三方依赖；错误用 `fmt.Errorf` 加 `%w` 包装。
- 包职责单一：`llm` 只做协议适配，`tools` 只做能力，`agent` 只做编排。
- 新增工具必须实现 `tools.Tool` 的三个方法，并返回结构化 `Result`。

## 验证方式

- 构建：`go build ./...`
- 测试：`go test ./...`
- 静态检查：`go vet ./...`

## 硬性规则

- 不要提交任何真实 API Key，凭证只从环境变量或本地 `prajnaeye.json` 读取。
- 破坏性 shell 命令（`rm -rf /`、`mkfs` 等）已在 `BashTool.Denied` 中拦截，不要绕过。
- 修改协议适配层后必须运行 `internal/llm` 的测试。
