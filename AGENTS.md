# peekgit 开发指南

## 技术栈
- Go 1.24+（CI/Release 使用 Go 1.26.4）
- 核心依赖：`github.com/charmbracelet/bubbletea`、`github.com/charmbracelet/bubbles`、`github.com/charmbracelet/lipgloss`、`github.com/google/go-github/v57`

## 目录结构

```text
cmd/peekgit/                  CLI 入口与参数解析
internal/cache/               内存 TTL 缓存
internal/config/              命令行参数与全局配置加载
internal/gitcli/              Git 命令封装与仓库状态解析
internal/model/               核心领域模型与状态枚举
internal/provider/github/     GitHub PR / Issues / CI 状态客户端
internal/tui/                 Bubbletea TUI 页面、表格与 Diff 视图
internal/workspace/           工作区与仓库扫描逻辑
scripts/                      覆盖率、变异测试与质量门禁脚本
```

## 常用命令
- `make check`：运行格式检查、单元测试、`go vet` 与编译构建
- `go test -race -count=1 ./...`：运行竞态检测测试
- `make quality`：运行全量覆盖率、变异测试与 CRAP 门禁

## 代码规范
- 遵循 Go 标准风格（`gofmt`），保持函数职责单一且圈复杂度低
- 编写 TUI / Config / CLI 测试时需隔离 `XDG_CONFIG_HOME`、`HOME`、`GH_TOKEN` 等环境变量

<!-- MANUAL ADDITIONS START -->
## Quality Standards & Tooling
- **Test Coverage**: Mandatory 100% statement coverage.
- **CRAP Threshold**: Maximum score of 8 per function (calculated via `go-crap`).
- **变异测试**：有效率与变异覆盖率均须达到 100%；使用 `make mutate` 精确校验原始报告，超时或跳过不得放行。

## Quality Commands
```bash
make test       # Run unit tests
make cover      # Run tests with coverage profile
make crap       # Check CRAP scores (threshold <= 8)
make mutate     # Run mutation testing
make quality    # Run full coverage + mutation + CRAP quality gate
```
<!-- MANUAL ADDITIONS END -->
