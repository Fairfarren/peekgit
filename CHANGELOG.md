# 变更记录

本文件用于记录 `peekgit` 的重要变更。

格式参考 Keep a Changelog，版本号遵循 Semantic Versioning。

## [Unreleased]

### Added

- CLI 支持 `--config`、`--version`/`-v`、`--help`/`-h`，并拒绝未识别的位置参数
- `config` 支持遵循 `XDG_CONFIG_HOME` 环境变量，并仅在文件 mtime/size 变更时重载配置
- TUI 详情页与启动页 PR/Issues 列表标题栏显示选中进度，详情页识别 `[Draft]` PR，Diff 视图支持鼠标滚轮滚动与 `h`/`l`/`Enter`/`Esc` 面板快捷操作
- GitHub 客户端支持 `GH_TOKEN` 环境变量、结合 Check Runs 与 Combined Status 汇总 CI 状态，并在仓库/账号刷新时按需失效缓存
- CI 增加 `go test -race -count=1 ./...` 竞态检测与 Windows/macOS 跨平台编译验证

### Changed

- 拆分 `internal/tui/app.go` 为多画面与组件文件，清理 `go-git`/`yaml.v3` 冗余依赖及未使用的死代码
- 统一表格表头语义（`AUTHOR` / `STATUS` / `LABELS`）、紧凑中文相对时间、`OPEN · ✓` CI 状态摘要与自适应浅/深色文件状态配色
- 将根目录示例配置重命名为 `config.example.json`，完善 `AGENTS.md`、`README.md` 与 `SECURITY.md`

### Fixed

- 修复 Diff 文件树路径分隔符对齐、列表索引越界、`diffSeq` 过期结果覆盖与首行滚动复位问题
- 修复 UTF-8 中文过滤退格与超长路径截断、并发 `pullAllCmd` 状态污染与 `Tea.Cmd` 闭包竞态问题
- 修复 GitHub Issues 过滤 PR 后的分页补全、打开链接错误提示反馈及 Git 非交互鉴权超时风险

## [v0.1.24]

### Changed

- 完善严格质量门禁体系（100% 语句覆盖率、CRAP 阈值 `<= 8` 与 100% 变异测试），并修复测试外部副作用隔离与错误契约问题

## [v0.1.23]

### Added

- 新增 `--help` 与 `--version` 命令行参数，并从构建元数据自动读取版本信息

## [v0.1.22]

### Added

- Diff 视图新增 `ctrl+u` 与 `ctrl+d` 逐行滚动快捷键

## [v0.1.21]

### Fixed

- 为单个及批量 `git pull` 操作（`f` / `F`）补齐卡片级即时加载动画反馈

## [v0.1.20]

### Documentation

- 补充 `CHANGELOG.md` 历史版本记录与 `CONTRIBUTING.md` Air 热重载开发指南

## [v0.1.19]

### Added
- 新增工作区扫描模式（Workspace Scan Mode），支持通过命令行参数快速扫描目录
- 统一 PR 和 Issues 表格的交互体验（UX）

## [v0.1.18]

### Changed
- 全面美化 UI/UX 视觉效果
- 优化超大 PR Diff 的加载与显示支持

### Fixed
- 修复界面动画效果相关的异常

## [v0.1.17]

### Added
- 在 README 中补充环境要求、Lazygit 安装说明及项目致谢

## [v0.1.16]

### Added
- 首页 PR 列表支持按下 `d` 键直接查看代码 Diff

## [v0.1.15]

### Fixed
- Release 工作流改用 GitHub App Token 检出代码，以确保有权限推送更新

## [v0.1.14]

### Fixed
- 移除 `.goreleaser.yaml` 中重复的 `skip_upload` 配置项

## [v0.1.13]

### Changed
- 统一 Release 流程，合并 Manifest 更新逻辑并修复路径处理问题

## [v0.1.12]

### Changed
- 合并 Homebrew 和 Scoop 的构建提交，消除冗余的 GitHub Action 运行记录

## [v0.1.11]

### Fixed
- 修复 Release 工作流中重复执行相同功能的问题

## [v0.1.10]

### Fixed
- 在 CI 配置中将 `RELEASE_APP_ID` 从变量（vars）改为加密密钥（secrets）

## [v0.1.9]

### Fixed
- GoReleaser 流程改用 GitHub App Token 进行身份验证

## [v0.1.8]

### Fixed
- 修复 Homebrew 和 Scoop 的自动更新 CI 流程

## [v0.1.7]

### Fixed
- 修复发布流程中的权限失败问题
- 统一 `peekgit` 命令入口

## [v0.1.6]

### Fixed
- 修正 GoReleaser 配置，确保 Homebrew formula 发布到正确的 tap 仓库

## [v0.1.5]

### Changed
- 全面优化 TUI 界面视觉效果

## [v0.1.4]

### Fixed
- 移除 PR 合并后重复触发的 CI 运行

## [v0.1.3]

### Fixed
- 修复发布流程中因受保护分支导致的推送失败问题

## [v0.1.2]

### Added
- 优化 Windows 安装说明与 Scoop 安装清单

## [v0.1.1]

### Changed
- 更新 CI/CD 配置以支持自动小版本发布

## [v0.1.0]

### Added
- 初始版本发布
- 将命令名从 `repo-monitor` 正式更名为 `peekgit`
- 添加 Homebrew 和 Scoop 的发布配置
