package tui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fairfarren/peekgit/internal/config"
	"github.com/Fairfarren/peekgit/internal/gitcli"
	"github.com/Fairfarren/peekgit/internal/model"
	ghprovider "github.com/Fairfarren/peekgit/internal/provider/github"
	"github.com/Fairfarren/peekgit/internal/workspace"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	gh "github.com/google/go-github/v57/github"
)

func Test_中文输入退格与截断_保持UTF8完整(t *testing.T) {
	if got := dropLastRune(""); got != "" {
		t.Fatalf("空串退格 = %q", got)
	}
	if got := dropLastRune("a"); got != "" {
		t.Fatalf("单字符退格 = %q", got)
	}
	if got := dropLastRune("中文"); got != "中" {
		t.Fatalf("中文退格 = %q", got)
	}

	a := newTestApp()
	a.filterMode = true
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("中文")})
	a.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if a.filterText != "中" {
		t.Fatalf("过滤中文退格后 = %q，期望 \"中\"", a.filterText)
	}

	leftCases := []struct {
		s     string
		width int
		want  string
	}{
		{"abc", -1, ""},
		{"abc", 0, ""},
		{"ab", 1, "…"},
		{"abc", 3, "abc"},
		{"abc", 2, "…c"},
		{"甲乙丙", 3, "…丙"},
		{"甲乙", 2, "…"},
	}
	for _, tc := range leftCases {
		if got := truncateLeftWithEllipsis(tc.s, tc.width); got != tc.want {
			t.Fatalf("左侧截断(%q,%d) = %q，期望 %q", tc.s, tc.width, got, tc.want)
		}
	}

	if got := renderDirTreeLine("", "abcdef", 2); got != "📂 abcdef/" {
		t.Fatalf("目录负余量 = %q", got)
	}
	if got := renderDirTreeLine("", "中文长目录名", 8); got != "📂 中…/" {
		t.Fatalf("目录中文截断 = %q", got)
	}
	if got := renderFileDiffTreeLine(treeLine{name: "abcdef"}, 7, false, false); got != " ~ abc…" {
		t.Fatalf("文件四宽度截断 = %q", got)
	}
	if got := renderFileDiffTreeLine(treeLine{name: "中文文件名称"}, 7, false, false); got != " ~ 中…" {
		t.Fatalf("文件中文截断 = %q", got)
	}
}

func Test_打开链接失败_通过消息写入错误横幅(t *testing.T) {
	orig := openBrowser
	t.Cleanup(func() { openBrowser = orig })
	openBrowser = func(string) error { return errors.New("无可用桌面浏览器") }

	a := fixtureApp()
	a.screen = screenDetail
	a.detailTab = tabPR
	a.prList[0].HTMLURL = "https://example.com/pr/1"

	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if cmd == nil {
		t.Fatal("有效链接应返回打开命令")
	}
	msg := cmd()
	a.Update(msg)

	if !strings.Contains(a.errText, "打开链接失败: 无可用桌面浏览器") {
		t.Fatalf("错误信息 = %q", a.errText)
	}
}

func Test_Diff顺序与过期响应_严格对齐并归顶(t *testing.T) {
	a := fixtureApp()
	a.screen = screenDiff
	a.diffLoading = true
	a.diffSeq = 2
	a.diffContent = "保留内容"

	// 过期 seq 必须忽略
	a.Update(diffLoadedMsg{seq: 1, content: "过期内容"})
	if !a.diffLoading || a.diffContent != "保留内容" {
		t.Fatalf("过期 diff 污染了当前状态: loading=%v content=%q", a.diffLoading, a.diffContent)
	}

	// 离开 diff 页面后迟到的同 seq 响应也必须忽略
	a.screen = screenDetail
	a.Update(diffLoadedMsg{seq: 2, content: "离开后内容"})
	if !a.diffLoading || a.diffContent != "保留内容" {
		t.Fatalf("非 diff 页响应污染了状态: loading=%v content=%q", a.diffLoading, a.diffContent)
	}

	// 正常进入 diff 并接收乱序文件，应按树顺序展示首项（dir/a.go）而非切片首项 z.go
	a.screen = screenDiff
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	a.Update(diffLoadedMsg{
		seq: 2,
		files: []FileDiff{
			{Path: "z.go", Content: "内容-z"},
			{Path: "dir/a.go", Content: "行1\n行2\n行3\n行4\n行5\n行6\n行7\n行8\n行9\n行10\n行11\n行12\n行13\n行14\n行15"},
		},
	})
	if a.diffLoading || a.currentDiffFilePath() != "dir/a.go" {
		t.Fatalf("首项标题 = %q，期望 dir/a.go", a.currentDiffFilePath())
	}
	if !strings.Contains(a.diffViewport.View(), "行1") {
		t.Fatalf("右侧正文应匹配首项 dir/a.go，实际=%q", a.diffViewport.View())
	}

	// 滚动后切换到下一文件应重置到顶部且标题对齐 z.go
	a.diffViewport.SetYOffset(3)
	a.Update(tea.KeyMsg{Type: tea.KeyDown})
	if a.diffFileIdx != 1 || a.currentDiffFilePath() != "z.go" || a.diffViewport.YOffset != 0 {
		t.Fatalf("切换后状态 = idx:%d path:%q offset:%d", a.diffFileIdx, a.currentDiffFilePath(), a.diffViewport.YOffset)
	}
	if !strings.Contains(a.diffViewport.View(), "内容-z") {
		t.Fatalf("切换后正文未对齐 z.go: %q", a.diffViewport.View())
	}

	// diffTree 为 nil 时面板按键安全不崩溃
	a.diffTree = nil
	a.handleDiffLeftPanelKey("down")
}

func Test_详情页加载态与强制刷新_清旧数据且绕过缓存(t *testing.T) {
	var prHits atomic.Int32
	var accountHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/user", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"login":"tester"}`))
	})
	mux.HandleFunc("/api/v3/repos/o/r/pulls", func(w http.ResponseWriter, _ *http.Request) {
		prHits.Add(1)
		_, _ = w.Write([]byte(`[{"number":1,"title":"new-pr","user":{"login":"u"}}]`))
	})
	mux.HandleFunc("/api/v3/repos/o/r/issues", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("/api/v3/search/issues", func(w http.ResponseWriter, _ *http.Request) {
		accountHits.Add(1)
		_, _ = w.Write([]byte(`{"items":[]}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ghc, _ := gh.NewClient(nil).WithEnterpriseURLs(srv.URL+"/", srv.URL+"/")
	a := newTestApp()
	a.gh = ghprovider.NewWithClient(ghc)
	a.git = gitcli.NewWithExecutor(mockGitExecForTest{fn: func(...string) (string, error) {
		return "https://github.com/o/r.git", nil
	}})
	a.screen = screenHome
	a.prList = []model.PullRequestItem{{Number: 99, Title: "old-pr"}}
	a.issues = []model.IssueItem{{Number: 88, Title: "old-issue"}}
	a.remoteErr = "old-err"

	_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !a.detailLoading || len(a.prList) != 0 || len(a.issues) != 0 || a.remoteErr != "" {
		t.Fatalf("进入新仓库应清空旧列表并进入加载态: loading=%v pr=%d issue=%d err=%q", a.detailLoading, len(a.prList), len(a.issues), a.remoteErr)
	}
	if !strings.Contains(a.viewDetail(), "加载中...") {
		t.Fatalf("PR 空列表加载态文案缺失")
	}
	a.detailTab = tabIssue
	if !strings.Contains(a.viewDetail(), "加载中...") {
		t.Fatalf("Issue 空列表加载态文案缺失")
	}

	a.Update(cmd())
	if a.detailLoading || prHits.Load() != 1 {
		t.Fatalf("首次加载未完成: loading=%v hits=%d", a.detailLoading, prHits.Load())
	}

	// 按 r 强制绕过 1 分钟缓存再次请求
	_, refreshCmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if !a.detailLoading || refreshCmd == nil {
		t.Fatal("详情按 r 应进入加载态并返回命令")
	}
	a.Update(refreshCmd())
	if prHits.Load() != 2 {
		t.Fatalf("详情按 r 应绕过缓存重新请求，实际 hits=%d", prHits.Load())
	}

	// 启动页 PR 按 r 同样绕过缓存，未认证返回 nil
	a.screen = screenWorkspaces
	a.startTab = startTabPR
	_, accCmd1 := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	a.Update(accCmd1())
	firstAccHits := accountHits.Load()
	_, accCmd2 := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	a.Update(accCmd2())
	if accountHits.Load() <= firstAccHits {
		t.Fatalf("账号按 r 应清缓存再次搜索: before=%d after=%d", firstAccHits, accountHits.Load())
	}

	a.gh = ghprovider.NewWithClient(nil)
	a.startLoading = false
	if _, nilCmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}); nilCmd != nil {
		t.Fatal("未认证按 r 不应生成远端加载命令")
	}
}

func Test_单仓拉取与越界选择_仅刷单仓且并发安全(t *testing.T) {
	a := newTestApp()
	a.screen = screenHome
	a.selectedIndex = -1
	if cur := a.currentRepo(); cur.Path != "" {
		t.Fatalf("负数索引应返回空仓库，实际 = %+v", cur)
	}

	// pullDoneMsg 匹配单仓，返回 repoRefreshDoneMsg 且递增 pending；不匹配则返回 nil
	a.repoRefreshPending = 0
	cmdSingle := a.handlePullDone(pullDoneMsg{repoPath: "/tmp/repo-a"})
	if cmdSingle == nil || a.repoRefreshPending != 1 {
		t.Fatalf("匹配仓库的 pullDone 应触发单仓刷新并记 pending=1，actual=%d", a.repoRefreshPending)
	}
	msgSingle := cmdSingle().(repoRefreshDoneMsg)
	a.Update(msgSingle)
	if a.repoRefreshPending != 0 || a.repoRefreshing["/tmp/repo-a"] {
		t.Fatalf("单仓刷新完成后应清零状态: pending=%d refreshing=%v", a.repoRefreshPending, a.repoRefreshing["/tmp/repo-a"])
	}
	if cmdNone := a.handlePullDone(pullDoneMsg{repoPath: "/tmp/not-exists"}); cmdNone != nil {
		t.Fatal("不存在仓库的 pullDone 应返回 nil")
	}

	// 并发拉取多仓库，混合成功失败
	a.cfg.Concurrency = 2
	a.git = gitcli.NewWithExecutor(pullResultExecutor{results: map[string]error{"/tmp/repo-b": errors.New("失败")}})
	allMsg := a.pullAllCmd([]string{"/tmp/repo-a", "/tmp/repo-b", "/tmp/repo-c"})().(pullAllDoneMsg)
	if allMsg.completed != 2 || allMsg.failed != 1 || allMsg.lastErr == nil {
		t.Fatalf("并发 pull 统计异常 = %+v", allMsg)
	}
}

func Test_越界选择与序号递增_边界动作不越界且精准递增(t *testing.T) {
	// 1. 首页 selectedIndex 越界时，viewHome/f/g/Enter 应钳制到最后一项
	a := newTestApp()
	a.screen = screenHome
	a.selectedIndex = 99
	homeView := a.viewHome()
	if !strings.Contains(homeView, "┏") || !strings.Contains(homeView, "repo-c") {
		t.Fatalf("首页越界应高亮最后一项 repo-c: %q", homeView)
	}

	cmdPull := a.handleHomeGitAction("f", a.repos)
	pullMsg := cmdPull().(pullDoneMsg)
	if pullMsg.repoPath != "/tmp/repo-c" {
		t.Fatalf("越界 pull 目标 = %q，期望 /tmp/repo-c", pullMsg.repoPath)
	}

	origLookPath := lookPath
	origExecCommand := execCommand
	t.Cleanup(func() { lookPath = origLookPath; execCommand = origExecCommand })
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	a.selectedIndex = 99
	if cmdLg := a.handleHomeGitAction("g", a.repos); cmdLg == nil {
		t.Fatal("越界 lazygit 应落到末项")
	}

	a.selectedIndex = 99
	a.openSelectedRepoDetail(a.repos)
	if a.selectedIndex != 2 || a.currentRepoPath() != "/tmp/repo-c" {
		t.Fatalf("越界进入详情应钳制到 2(/tmp/repo-c)，实际=%d(%q)", a.selectedIndex, a.currentRepoPath())
	}

	// 2. 启动页 PR 与详情页 PR 按 d 打开 Diff 均应递增 diffSeq
	b := fixtureApp()
	b.screen = screenWorkspaces
	b.startTab = startTabPR
	b.diffSeq = 1
	_, cmdAccDiff := b.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if b.diffSeq != 2 || cmdAccDiff == nil {
		t.Fatalf("账号页进入 Diff 应递增 diffSeq 至 2，实际=%d", b.diffSeq)
	}
	if msg := cmdAccDiff().(diffLoadedMsg); msg.seq != 2 {
		t.Fatalf("账号页 Diff 消息 seq = %d，期望 2", msg.seq)
	}

	b.screen = screenDetail
	b.detailTab = tabPR
	b.diffSeq = 2
	_, cmdDetailDiff := b.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if b.diffSeq != 3 || cmdDetailDiff == nil {
		t.Fatalf("详情页进入 Diff 应递增 diffSeq 至 3，实际=%d", b.diffSeq)
	}
	if msg := cmdDetailDiff().(diffLoadedMsg); msg.seq != 3 {
		t.Fatalf("详情页 Diff 消息 seq = %d，期望 3", msg.seq)
	}

	// 3. renderFileTree 对异常越界的 diffLeftOffset 应安全钳制到末页
	b.diffTree = BuildDiffTree([]FileDiff{
		{Path: "1.go"}, {Path: "2.go"}, {Path: "3.go"}, {Path: "4.go"}, {Path: "5.go"},
	})
	b.diffLeftOffset = 99
	renderedTree := b.renderFileTree(30, 3)
	if !strings.Contains(renderedTree, "3.go") || !strings.Contains(renderedTree, "5.go") {
		t.Fatalf("越界偏移应钳制显示最后 3 行，实际=%q", renderedTree)
	}
}

func Test_工作区计数去重与配置Stat热加载(t *testing.T) {
	// 1. 工作区同时包含通配符和子仓库路径时应去重计数
	root := t.TempDir()
	repo1 := filepath.Join(root, "repo1")
	if err := os.MkdirAll(filepath.Join(repo1, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	counts := calcWorkspaceCounts(config.WorkspaceMap{
		"ws": {filepath.Join(root, "*"), repo1},
	}, []string{"ws"})
	if counts["ws"] != 1 {
		t.Fatalf("工作区去重计数 = %d，期望 1", counts["ws"])
	}

	// 2. --config 模式初始化记录文件状态，文件未变化时跳过读取与解析
	cfgPath := filepath.Join(t.TempDir(), "custom.json")
	if err := os.WriteFile(cfgPath, []byte(`{"workspaces":{"alpha":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse([]string{"--config", cfgPath, "--no-github"})
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg)

	msgUnchanged := a.reloadGlobalConfigCmd()().(configReloadedMsg)
	if !msgUnchanged.unchanged {
		t.Fatalf("配置未变更应返回 unchanged=true，实际 = %+v", msgUnchanged)
	}
	if cmd := a.handleConfigReloaded(msgUnchanged); cmd != nil {
		t.Fatal("unchanged 消息不应产生任何命令")
	}

	// 修改文件并确保 ModTime/Size 发生变化后，触发热重载并更新 configState
	if err := os.WriteFile(cfgPath, []byte(`{"workspaces":{"beta":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(5 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)

	msgChanged := a.reloadGlobalConfigCmd()().(configReloadedMsg)
	if msgChanged.unchanged || msgChanged.err != nil {
		t.Fatalf("配置已修改应重新加载，实际 = %+v", msgChanged)
	}
	a.handleConfigReloaded(msgChanged)
	if len(a.workspaces) != 1 || a.workspaces[0] != "beta" {
		t.Fatalf("热重载后工作区 = %v，期望 [beta]", a.workspaces)
	}

	// 再次未变更时命中新缓存状态
	if second := a.reloadGlobalConfigCmd()().(configReloadedMsg); !second.unchanged {
		t.Fatalf("二次轮询未修改应返回 unchanged=true，实际 = %+v", second)
	}

	// 配置文件被删除后，stat 报 IsNotExist 应视作状态变更并回退为空工作区
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	msgRemoved := a.reloadGlobalConfigCmd()().(configReloadedMsg)
	if msgRemoved.unchanged || msgRemoved.err != nil {
		t.Fatalf("配置文件删除后应重载，实际 = %+v", msgRemoved)
	}
	a.handleConfigReloaded(msgRemoved)
	if len(a.workspaces) != 0 || a.configState.exists {
		t.Fatalf("配置删除后工作区应清空且 exists=false，workspaces=%v state=%+v", a.workspaces, a.configState)
	}

	// 3. statFile 出错与默认路径解析出错分支
	origStat := statFile
	t.Cleanup(func() { statFile = origStat })
	statFile = func(string) (os.FileInfo, error) {
		return nil, errors.New("stat 拒绝访问")
	}
	msgStatErr := a.reloadGlobalConfigCmd()().(configReloadedMsg)
	if msgStatErr.err == nil {
		t.Fatal("stat 失败应返回错误")
	}

	statFile = origStat
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	aNoPath := New(config.Config{NoGitHub: true})
	msgResolveErr := aNoPath.reloadGlobalConfigCmd()().(configReloadedMsg)
	if msgResolveErr.err == nil {
		t.Fatal("无法解析配置路径时应返回错误")
	}
}

func Test_第三批_文件状态自适应配色与图标摘要(t *testing.T) {
	styleCases := []struct {
		name  string
		style lipgloss.Style
		light string
		dark  string
	}{
		{"new", FileStatusNewStyle, "#1B8C3A", "#5FD97F"},
		{"del", FileStatusDelStyle, "#B83232", "#FF6B6B"},
		{"mod", FileStatusModStyle, "#B8860B", "#FFD700"},
	}
	for _, tc := range styleCases {
		got, ok := tc.style.GetForeground().(lipgloss.AdaptiveColor)
		if !ok || got.Light != tc.light || got.Dark != tc.dark {
			t.Fatalf("%s 应为 AdaptiveColor(%s/%s)，实际=%#v", tc.name, tc.light, tc.dark, tc.style.GetForeground())
		}
		if tc.style.Render("+") == "" {
			t.Fatalf("%s Render 结果不应为空", tc.name)
		}
	}

	origDark := lipgloss.HasDarkBackground()
	t.Cleanup(func() { lipgloss.SetHasDarkBackground(origDark) })
	lipgloss.SetHasDarkBackground(false)
	lightOut := FileStatusNewStyle.Render("+")
	lipgloss.SetHasDarkBackground(true)
	darkOut := FileStatusNewStyle.Render("+")
	if lightOut == "" || darkOut == "" {
		t.Fatalf("明暗背景下 FileStatusNewStyle 渲染均不应为空")
	}

	iconCases := []struct {
		input string
		want  string
	}{
		{"SUCCESS", "✓"},
		{" success ", "✓"},
		{"FAILURE", "✗"},
		{"ERROR", "✗"},
		{"PENDING", "…"},
		{"UNKNOWN", "-"},
		{"", "-"},
	}
	for _, tc := range iconCases {
		if got := ciIcon(tc.input); got != tc.want {
			t.Fatalf("ciIcon(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	if got := prStartLabelSummary("", "PENDING"); got != "OPEN · …" {
		t.Fatalf("空 state 摘要 = %q", got)
	}
	if got := prStartLabelSummary(" DRAFT ", "FAILURE"); got != "DRAFT · ✗" {
		t.Fatalf("非空 state 摘要 = %q", got)
	}

	if got := accountIssueRelationTag(model.AccountIssueItem{CreatedByMe: true, AssignedToMe: true}); got != "[我创建+指派我] " {
		t.Fatalf("我创建+指派我标签 = %q", got)
	}
	if got := accountIssueRelationTag(model.AccountIssueItem{CreatedByMe: true}); got != "[我创建] " {
		t.Fatalf("我创建标签 = %q", got)
	}
	if got := accountIssueRelationTag(model.AccountIssueItem{AssignedToMe: true}); got != "[指派我] " {
		t.Fatalf("指派我标签 = %q", got)
	}
	if got := accountIssueRelationTag(model.AccountIssueItem{}); got != "" {
		t.Fatalf("无关系标签 = %q", got)
	}
}

func Test_第三批_列表列宽与相对时间与页脚裁切(t *testing.T) {
	colCases := []struct {
		total int
		idW   int
		wantT int
		wantL int
		wantU int
	}{
		{58, 4, 20, 16, 12},
		{55, 4, 20, 13, 12},
		{52, 4, 20, 10, 12},
		{51, 4, 20, 10, 11},
		{40, 4, 10, 10, 10},
	}
	for _, tc := range colCases {
		titleW, labelsW, updatedW := issueTableColumnWidths(tc.total, tc.idW)
		if titleW != tc.wantT || labelsW != tc.wantL || updatedW != tc.wantU {
			t.Fatalf("width=%d idW=%d got=(%d,%d,%d) want=(%d,%d,%d)", tc.total, tc.idW, titleW, labelsW, updatedW, tc.wantT, tc.wantL, tc.wantU)
		}
	}

	if got := issueTableHeader(80, 4); !strings.Contains(got, "LABELS") {
		t.Fatalf("Issue 表头应含 LABELS: %q", got)
	}
	if got := detailPRTableHeader(80, 4); !strings.Contains(got, "AUTHOR") {
		t.Fatalf("详情 PR 表头应含 AUTHOR: %q", got)
	}
	if got := startPRTableHeader(80, 4); !strings.Contains(got, "STATUS") {
		t.Fatalf("起始页 PR 表头应含 STATUS: %q", got)
	}

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	relCases := []struct {
		at   time.Time
		want string
	}{
		{time.Time{}, "-"},
		{now.Add(-59 * time.Second), "刚刚"},
		{now.Add(-1 * time.Minute), "1分钟前"},
		{now.Add(-59 * time.Minute), "59分钟前"},
		{now.Add(-1 * time.Hour), "1小时前"},
		{now.Add(-23 * time.Hour), "23小时前"},
		{now.Add(-24 * time.Hour), "1天前"},
		{now.Add(-29 * 24 * time.Hour), "29天前"},
		{now.Add(-30 * 24 * time.Hour), "1个月前"},
		{now.Add(-364 * 24 * time.Hour), "12个月前"},
		{now.Add(-365 * 24 * time.Hour), "1年前"},
	}
	for _, tc := range relCases {
		if got := formatRelativeTime(tc.at, now); got != tc.want {
			t.Fatalf("formatRelativeTime(%v) = %q, want %q", tc.at, got, tc.want)
		}
	}

	outNoWidth := composeWithFooter(0, 3, []string{"line1"}, "short\nsecond")
	if strings.Count(outNoWidth, "\n") != 3 || !strings.Contains(outNoWidth, "second") {
		t.Fatalf("width=0 composeWithFooter 不应裁切多行页脚: %q", outNoWidth)
	}
	outClipped := composeWithFooter(16, 3, []string{"line1"}, strings.Repeat("很长的帮助提示-", 8))
	lines := strings.Split(outClipped, "\n")
	if len(lines) != 3 || lipgloss.Width(lines[2]) > 16 {
		t.Fatalf("width=16 页脚应严格单行且不超过16列: lines=%d width=%d", len(lines), lipgloss.Width(lines[2]))
	}
	outMultiClipped := composeWithFooter(16, 3, []string{"line1"}, "first\nsecond")
	if strings.Contains(outMultiClipped, "second") {
		t.Fatalf("width>0 composeWithFooter 应将页脚限制为单行: %q", outMultiClipped)
	}
}

func Test_第三批_卡片渲染GitHub模式截断与过滤帮助(t *testing.T) {
	a := newTestApp()
	a.cfg.NoGitHub = false
	a.cardWidth = 22
	prCount := 3
	issueCount := 7
	repo := model.RepoStatus{
		Name:      "super-long-repository-name",
		Path:      "/tmp/r1",
		Branch:    "feature/very-long-branch-name",
		Sync:      model.SyncAhead,
		Ahead:     2,
		Dirty:     true,
		PROpen:    &prCount,
		IssueOpen: &issueCount,
		Error:     model.RepoErrFetch,
	}
	a.repoRefreshing["/tmp/r1"] = true

	cardGH := a.renderCard(repo, true)
	if !strings.Contains(cardGH, "PR 3") || !strings.Contains(cardGH, "Issues 7") || !strings.Contains(cardGH, "!fetch") {
		t.Fatalf("GitHub 开启卡片应展示 PR/Issues 与错误标识: %q", cardGH)
	}
	if !strings.Contains(cardGH, "…") {
		t.Fatalf("超长仓库名与分支在窄卡片应触发省略号截断: %q", cardGH)
	}

	repoNil := model.RepoStatus{Name: "r2", Branch: "main", Sync: model.SyncSynced}
	cardNil := a.renderCard(repoNil, false)
	if !strings.Contains(cardNil, "PR -") || !strings.Contains(cardNil, "Issues -") {
		t.Fatalf("未加载数量时应显示 PR - 与 Issues -: %q", cardNil)
	}

	a.cfg.NoGitHub = true
	cardNoGH := a.renderCard(repo, false)
	if strings.Contains(cardNoGH, "Issues") || !strings.Contains(cardNoGH, "!fetch") {
		t.Fatalf("--no-github 卡片应省略 GitHub 行并内联错误标识: %q", cardNoGH)
	}
	if lipgloss.Height(cardNoGH) >= lipgloss.Height(cardGH) {
		t.Fatalf("--no-github 紧凑卡片高度(%d)应小于普通卡片(%d)", lipgloss.Height(cardNoGH), lipgloss.Height(cardGH))
	}

	a.cardWidth = 14
	a.workspaceCounts = map[string]int{"very-long-workspace-name": 12}
	a.workspaceChecking["very-long-workspace-name"] = true
	wsSpin := a.renderWorkspaceCard("very-long-workspace-name", false)
	if !strings.Contains(wsSpin, "…") {
		t.Fatalf("工作区卡片窄宽度应截断名称: %q", wsSpin)
	}
	delete(a.workspaceChecking, "very-long-workspace-name")
	a.workspaceHasUpdate["very-long-workspace-name"] = true
	wsUpdate := a.renderWorkspaceCard("very-long-workspace-name", true)
	if !strings.Contains(wsUpdate, "↓") || !strings.Contains(wsUpdate, "…") {
		t.Fatalf("有更新的工作区卡片应展示 ↓ 且名称截断: %q", wsUpdate)
	}

	a.repos = []model.RepoStatus{repo, repoNil}
	a.filterMode = false
	a.filterText = " super "
	filteredLines := a.appendFilterStatusLine([]string{"head"})
	if len(filteredLines) != 2 || !strings.Contains(filteredLines[1], "过滤: super (1/2)") {
		t.Fatalf("过滤状态栏内容异常: %#v", filteredLines)
	}

	a.cfg.WorkspaceMode = true
	if !strings.Contains(a.buildHomeHelpText(), "退出") {
		t.Fatalf("工作区模式首页帮助栏应显示 退出: %q", a.buildHomeHelpText())
	}
	a.cfg.WorkspaceMode = false
	if !strings.Contains(a.buildHomeHelpText(), "返回") {
		t.Fatalf("多工作区首页帮助栏应显示 返回: %q", a.buildHomeHelpText())
	}

	// 卡片与分支宽度精确边界（击杀 width - 4 / 1+spinner / branchAvail 算术变异）
	a.repoRefreshing = make(map[string]bool)
	a.cardWidth = 14
	fitCard := a.renderCard(model.RepoStatus{Name: "1234567890", Branch: "b", Sync: model.SyncSynced}, false)
	if !strings.Contains(fitCard, "1234567890") || strings.Contains(fitCard, "…") {
		t.Fatalf("宽度恰好 10 的仓库名不应截断: %q", fitCard)
	}
	cutCard := a.renderCard(model.RepoStatus{Name: "12345678901", Branch: "b", Sync: model.SyncSynced}, false)
	if !strings.Contains(cutCard, "123456789…") || strings.Contains(cutCard, "12345678901") {
		t.Fatalf("宽度 11 的仓库名应精确截断为 123456789…: %q", cutCard)
	}

	a.repoRefreshing["/tmp/spin"] = true
	spinFit := a.renderCard(model.RepoStatus{Name: "1234567", Path: "/tmp/spin", Branch: "b", Sync: model.SyncSynced}, false)
	if !strings.Contains(spinFit, "1234567") || strings.Contains(spinFit, "…") {
		t.Fatalf("带 spinner 时宽度 7 的仓库名不应截断: %q", spinFit)
	}
	spinCut := a.renderCard(model.RepoStatus{Name: "12345678", Path: "/tmp/spin", Branch: "b", Sync: model.SyncSynced}, false)
	if !strings.Contains(spinCut, "123456…") || strings.Contains(spinCut, "12345678") {
		t.Fatalf("带 spinner 时宽度 8 的仓库名应精确截断为 123456…: %q", spinCut)
	}

	a.cardWidth = 20
	branchFit := a.renderCard(model.RepoStatus{Name: "ok", Branch: "12345", Sync: model.SyncSynced}, false)
	if !strings.Contains(branchFit, "12345") || strings.Contains(branchFit, "…") {
		t.Fatalf("可用分支宽度 5 时 5 字符分支不应截断: %q", branchFit)
	}
	branchCut := a.renderCard(model.RepoStatus{Name: "ok", Branch: "123456", Sync: model.SyncSynced}, false)
	if !strings.Contains(branchCut, "1234…") || strings.Contains(branchCut, "123456") {
		t.Fatalf("可用分支宽度 5 时 6 字符分支应精确截断为 1234…: %q", branchCut)
	}

	// 工作区卡片名称宽度精确边界
	a.cardWidth = 14
	a.workspaceChecking = make(map[string]bool)
	a.workspaceHasUpdate = make(map[string]bool)
	a.workspaceCounts["1234567890"] = 1
	a.workspaceCounts["12345678901"] = 1
	a.workspaceCounts["1234567"] = 1
	a.workspaceCounts["12345678"] = 1
	wsExactFit := a.renderWorkspaceCard("1234567890", false)
	if !strings.Contains(wsExactFit, "1234567890") || strings.Contains(wsExactFit, "…") {
		t.Fatalf("工作区名恰好 10 字符不应截断: %q", wsExactFit)
	}
	wsExactCut := a.renderWorkspaceCard("12345678901", false)
	if !strings.Contains(wsExactCut, "123456789…") || strings.Contains(wsExactCut, "12345678901") {
		t.Fatalf("工作区名 11 字符应精确截断为 123456789…: %q", wsExactCut)
	}
	a.workspaceChecking["1234567"] = true
	a.workspaceChecking["12345678"] = true
	wsSpinFit := a.renderWorkspaceCard("1234567", false)
	if !strings.Contains(wsSpinFit, "1234567") || strings.Contains(wsSpinFit, "…") {
		t.Fatalf("带检查动画时 7 字符工作区名不应截断: %q", wsSpinFit)
	}
	wsSpinCut := a.renderWorkspaceCard("12345678", false)
	if !strings.Contains(wsSpinCut, "123456…") || strings.Contains(wsSpinCut, "12345678") {
		t.Fatalf("带检查动画时 8 字符工作区名应精确截断为 123456…: %q", wsSpinCut)
	}
}

func Test_第三批_页签进度条Draft前缀与键盘鼠标交互(t *testing.T) {
	a := newTestApp()
	a.width = 100
	a.height = 20

	// 起始页 PR / Issue 进度指示
	a.startTab = startTabPR
	if h, _ := a.buildStartTabsHeader(); strings.Contains(h, "(") {
		t.Fatalf("空起始 PR 不应显示进度: %q", h)
	}
	a.startPRs = []model.AccountPullRequestItem{{Number: 1}, {Number: 2}}
	a.startPRIdx = 1
	if h, _ := a.buildStartTabsHeader(); !strings.Contains(h, "(2/2)") {
		t.Fatalf("起始页 PR 应显示 (2/2): %q", h)
	}
	a.startTab = startTabIssue
	if h, _ := a.buildStartTabsHeader(); strings.Contains(h, "(") {
		t.Fatalf("空起始 Issues 不应显示进度: %q", h)
	}
	a.startIssues = []model.AccountIssueItem{{Number: 9, Title: "t1"}}
	a.startIssueIdx = 0
	if h, _ := a.buildStartTabsHeader(); !strings.Contains(h, "(1/1)") {
		t.Fatalf("起始页 Issues 应显示 (1/1): %q", h)
	}

	// 详情页进度指示与 [Draft] 前缀
	a.detailTab = tabPR
	if a.detailProgressText() != "" {
		t.Fatalf("空详情 PR 列表进度应为空: %q", a.detailProgressText())
	}
	a.prList = []model.PullRequestItem{{Number: 5, Title: "wip", Draft: true}, {Number: 6, Title: "ready"}}
	a.detailPRIdx = 0
	if got := a.detailProgressText(); !strings.Contains(got, "(1/2)") {
		t.Fatalf("详情 PR 进度应为 (1/2): %q", got)
	}
	prLines := strings.Join(a.buildDetailPRListLines(10), "\n")
	if !strings.Contains(prLines, "[Draft] wip") {
		t.Fatalf("Draft PR 应带 [Draft] 前缀: %q", prLines)
	}
	a.detailTab = tabIssue
	a.issues = nil
	if got := a.detailProgressText(); got != "" {
		t.Fatalf("空详情 Issue 列表进度应为空: %q", got)
	}
	a.issues = []model.IssueItem{{Number: 8, Title: "bug"}}
	a.detailISIdx = 0
	if got := a.detailProgressText(); !strings.Contains(got, "(1/1)") {
		t.Fatalf("详情 Issue 进度应为 (1/1): %q", got)
	}

	// 详情页 ctrl+c 退出与 Esc 返回
	a.screen = screenDetail
	if _, cmd := a.updateDetail(tea.KeyMsg{Type: tea.KeyEsc}); cmd != nil || a.screen != screenHome {
		t.Fatalf("详情页 Esc 应返回首页，screen=%v", a.screen)
	}
	a.screen = screenDetail
	if _, cmd := a.updateDetail(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Fatal("详情页 ctrl+c 应返回退出命令")
	}

	// Diff 页加载中 / 极小高度 / 键盘面板切换 / ctrl+c / 鼠标滚轮
	a.screen = screenDiff
	a.diffSourceScreen = screenDetail
	a.diffLoading = true
	if out := a.viewDiff(); !strings.Contains(out, "加载 diff 中...") {
		t.Fatalf("diffLoading 应渲染加载状态: %q", out)
	}
	a.diffLoading = false
	a.width = 100
	a.height = 1
	if out := a.viewDiff(); !strings.Contains(out, "返回") || strings.Contains(out, "滚动") {
		t.Fatalf("极小高度应仅渲染紧凑返回页脚而不含滚动提示: %q", out)
	}
	a.height = 20

	if _, cmd := a.updateDiff(tea.KeyMsg{Type: tea.KeyCtrlC}); cmd == nil {
		t.Fatal("Diff 页 ctrl+c 应返回退出命令")
	}
	a.diffFocusLeft = true
	a.handleDiffGlobalKey("l", false)
	if a.diffFocusLeft {
		t.Fatal("Diff 页 l 键应切至右侧面板")
	}
	a.handleDiffGlobalKey("h", false)
	if !a.diffFocusLeft {
		t.Fatal("Diff 页 h 键应切回左侧面板")
	}
	a.diffTree = &DiffTree{
		FileList: []string{"a.go"},
		Files:    []FileDiff{{Path: "a.go", Content: "diff"}},
	}
	a.handleDiffLeftPanelKey("enter")
	if a.diffFocusLeft {
		t.Fatal("Diff 左侧按 enter 应切焦到右侧面板")
	}
	a.handleDiffGlobalKey("esc", false)
	if a.screen != screenDetail {
		t.Fatalf("Diff 页 Esc 应返回来源页 screenDetail，实际=%v", a.screen)
	}

	// 鼠标滚轮：非 Diff 页忽略，Diff 页精确滚动 3 行
	a.screen = screenHome
	_, cmdMouseIgnored := a.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	if cmdMouseIgnored != nil || a.handleMouseMsg(tea.MouseMsg{Button: tea.MouseButtonWheelDown}) {
		t.Fatal("非 Diff 页应忽略鼠标事件")
	}
	a.screen = screenDiff
	a.diffViewport.Width = 40
	a.diffViewport.Height = 5
	a.diffViewport.SetContent(strings.Repeat("line\n", 30))
	a.diffViewport.YOffset = 0
	a.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown})
	if a.diffViewport.YOffset != 3 {
		t.Fatalf("Diff 页滚轮下滚应增加 3 行，实际=%d", a.diffViewport.YOffset)
	}
	a.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp})
	if a.diffViewport.YOffset != 0 {
		t.Fatalf("Diff 页滚轮上滚应减少 3 行回 0，实际=%d", a.diffViewport.YOffset)
	}
	if a.handleMouseMsg(tea.MouseMsg{Button: tea.MouseButtonLeft}) {
		t.Fatal("左键点击事件在当前实现应返回 false")
	}
}

func Test_审查修复_后台扫描与配置热更新无数据竞争(t *testing.T) {
	origScan := scanWorkspaceReposFn
	t.Cleanup(func() { scanWorkspaceReposFn = origScan })

	var hits atomic.Int32
	scanWorkspaceReposFn = func(cfg config.Config, _ []string) ([]workspace.RepoDir, error) {
		hits.Add(1)
		_ = len(cfg.Global.Workspaces)
		return nil, nil
	}

	a := newTestApp()
	cmdRefresh := a.refreshAllCmd()
	cmdCheck := a.workspaceCheckOneCmd("ws1", []string{"/tmp/repo-a"})

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_ = cmdRefresh()
	}()
	go func() {
		defer wg.Done()
		<-start
		_ = cmdCheck()
	}()

	close(start)
	for i := 0; i < 10; i++ {
		a.applyGlobalConfig(config.GlobalConfig{
			Workspaces: config.WorkspaceMap{"ws2": {"/tmp/repo-b"}},
		})
	}
	wg.Wait()

	if hits.Load() != 2 {
		t.Fatalf("应完成 2 次并发工作区扫描，实际 = %d", hits.Load())
	}
}

func Test_审查修复_详情刷新缩减列表钳制索引防越界(t *testing.T) {
	origOpen := openBrowser
	t.Cleanup(func() { openBrowser = origOpen })
	var opened []string
	openBrowser = func(u string) error {
		opened = append(opened, u)
		return nil
	}

	a := newTestApp()
	a.screen = screenDetail
	a.detailTab = tabPR
	a.prList = []model.PullRequestItem{
		{Number: 1, Title: "p1", HTMLURL: "https://example.com/pr/1"},
		{Number: 2, Title: "p2", HTMLURL: "https://example.com/pr/2"},
		{Number: 3, Title: "p3", HTMLURL: "https://example.com/pr/3"},
	}
	a.issues = []model.IssueItem{
		{Number: 1, Title: "i1", HTMLURL: "https://example.com/issue/1"},
		{Number: 2, Title: "i2", HTMLURL: "https://example.com/issue/2"},
		{Number: 3, Title: "i3", HTMLURL: "https://example.com/issue/3"},
	}
	a.detailPRIdx = 2
	a.detailISIdx = 2

	// 场景 A：列表从 3 项缩减为 1 项，应精确钳制到索引 0 且不触发越界崩溃
	a.handleRemoteLoaded(remoteLoadedMsg{
		repoPath: a.currentRepoPath(),
		prs:      []model.PullRequestItem{{Number: 10, Title: "only-pr", HTMLURL: "https://example.com/pr/10"}},
		issues:   []model.IssueItem{{Number: 20, Title: "only-issue", HTMLURL: "https://example.com/issue/20"}},
	})
	if a.detailPRIdx != 0 || a.detailISIdx != 0 {
		t.Fatalf("列表缩减后索引应钳制为 0: prIdx=%d isIdx=%d", a.detailPRIdx, a.detailISIdx)
	}
	if got := a.detailProgressText(); !strings.Contains(got, "(1/1)") {
		t.Fatalf("缩减后 PR 进度应为 (1/1): %q", got)
	}
	if _, cmdD := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}}); cmdD == nil {
		t.Fatal("钳制后按 d 打开 PR Diff 不应越界且应返回命令")
	}
	a.screen = screenDetail
	_, cmdPRURL := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if cmdPRURL == nil {
		t.Fatal("钳制后按 o 打开 PR 链接应返回命令")
	}
	_ = cmdPRURL()

	a.detailTab = tabIssue
	if got := a.detailProgressText(); !strings.Contains(got, "(1/1)") {
		t.Fatalf("缩减后 Issue 进度应为 (1/1): %q", got)
	}
	_, cmdIssueURL := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if cmdIssueURL == nil {
		t.Fatal("钳制后按 o 打开 Issue 链接应返回命令")
	}
	_ = cmdIssueURL()
	if len(opened) != 2 || opened[0] != "https://example.com/pr/10" || opened[1] != "https://example.com/issue/20" {
		t.Fatalf("打开链接目标不符合缩减后首项: %v", opened)
	}

	// 场景 B：刷新结果为空列表时同样应归零索引
	a.detailPRIdx = 1
	a.detailISIdx = 1
	a.handleRemoteLoaded(remoteLoadedMsg{repoPath: a.currentRepoPath()})
	if a.detailPRIdx != 0 || a.detailISIdx != 0 {
		t.Fatalf("空列表刷新后索引应归零: prIdx=%d isIdx=%d", a.detailPRIdx, a.detailISIdx)
	}
}

func Test_审查修复_重叠刷新与拉取状态隔离_计数精确归零(t *testing.T) {
	a := newTestApp()
	a.screen = screenHome
	a.repos = []model.RepoStatus{
		{Name: "repo-a", Path: "/tmp/repo-a", Branch: "init"},
		{Name: "repo-b", Path: "/tmp/repo-b", Branch: "init"},
	}

	// 1. 启动全量刷新，再在未完成前对 repo-a 执行 f pull 与 pullDone 叠加单仓刷新
	_ = a.refreshAllCmd()
	a.handleRefreshDone(refreshDoneMsg{
		seq: a.refreshSeq,
		repos: []workspace.RepoDir{
			{Name: "repo-a", Path: "/tmp/repo-a"},
			{Name: "repo-b", Path: "/tmp/repo-b"},
		},
	})
	if a.repoRefreshPending != 2 || !a.loading {
		t.Fatalf("全量刷新中状态异常: pending=%d loading=%v", a.repoRefreshPending, a.loading)
	}

	a.selectedIndex = 0
	if cmdPull := a.handleHomeGitAction("f", a.repos); cmdPull == nil || !a.repoPulling["/tmp/repo-a"] || a.repoRefreshPending != 2 {
		t.Fatalf("按 f 应仅设置 repoPulling 且不重复增加 pending: pulling=%v pending=%d", a.repoPulling["/tmp/repo-a"], a.repoRefreshPending)
	}

	cmdRepoRefresh := a.handlePullDone(pullDoneMsg{repoPath: "/tmp/repo-a"})
	if cmdRepoRefresh == nil || a.repoPulling["/tmp/repo-a"] || a.repoRefreshPending != 2 || a.repoRefreshSeq["/tmp/repo-a"] != 1 {
		t.Fatalf("pullDone 后叠加刷新状态异常: cmd=%v pulling=%v pending=%d seq=%d", cmdRepoRefresh != nil, a.repoPulling["/tmp/repo-a"], a.repoRefreshPending, a.repoRefreshSeq["/tmp/repo-a"])
	}

	// 被取代的旧全量刷新响应到达时必须丢弃，既不覆盖分支，也不递减 pending
	a.handleRepoRefreshDone(repoRefreshDoneMsg{
		seq:     a.refreshSeq,
		repoSeq: 0,
		status:  model.RepoStatus{Name: "repo-a", Path: "/tmp/repo-a", Branch: "stale"},
	})
	if a.repos[0].Branch == "stale" || !a.repoRefreshing["/tmp/repo-a"] || a.repoRefreshPending != 2 || !a.loading {
		t.Fatalf("过期全量响应不应生效: branch=%q refreshing=%v pending=%d loading=%v", a.repos[0].Branch, a.repoRefreshing["/tmp/repo-a"], a.repoRefreshPending, a.loading)
	}

	// 最新的 pull 后单仓刷新到达，精确更新分支并递减至 1
	a.handleRepoRefreshDone(repoRefreshDoneMsg{
		seq:     a.refreshSeq,
		repoSeq: 1,
		status:  model.RepoStatus{Name: "repo-a", Path: "/tmp/repo-a", Branch: "fresh"},
	})
	if a.repos[0].Branch != "fresh" || a.repoRefreshing["/tmp/repo-a"] || a.repoRefreshPending != 1 || !a.loading {
		t.Fatalf("最新单仓响应处理异常: branch=%q refreshing=%v pending=%d loading=%v", a.repos[0].Branch, a.repoRefreshing["/tmp/repo-a"], a.repoRefreshPending, a.loading)
	}

	// repo-b 到达后，pending 精确归零且 loading 关闭
	a.handleRepoRefreshDone(repoRefreshDoneMsg{
		seq:     a.refreshSeq,
		repoSeq: 0,
		status:  model.RepoStatus{Name: "repo-b", Path: "/tmp/repo-b", Branch: "ok"},
	})
	if a.repoRefreshPending != 0 || a.loading {
		t.Fatalf("全部仓库完成后 pending 与 loading 应归零: pending=%d loading=%v", a.repoRefreshPending, a.loading)
	}

	// 2. 空闲状态连续两次 pullDone 重叠触发同一仓库单仓刷新（基于已有序号 1 继续递增至 3）
	_ = a.handlePullDone(pullDoneMsg{repoPath: "/tmp/repo-a"})
	_ = a.handlePullDone(pullDoneMsg{repoPath: "/tmp/repo-a"})
	if a.repoRefreshPending != 1 || a.repoRefreshSeq["/tmp/repo-a"] != 3 {
		t.Fatalf("连续重叠单仓刷新计数或序号异常: pending=%d seq=%d", a.repoRefreshPending, a.repoRefreshSeq["/tmp/repo-a"])
	}
	a.handleRepoRefreshDone(repoRefreshDoneMsg{
		seq:     a.refreshSeq,
		repoSeq: 2,
		status:  model.RepoStatus{Name: "repo-a", Path: "/tmp/repo-a", Branch: "old-pull"},
	})
	if a.repoRefreshPending != 1 || !a.repoRefreshing["/tmp/repo-a"] {
		t.Fatalf("repoSeq=2 的旧刷新应被忽略: pending=%d refreshing=%v", a.repoRefreshPending, a.repoRefreshing["/tmp/repo-a"])
	}
	a.handleRepoRefreshDone(repoRefreshDoneMsg{
		seq:     a.refreshSeq,
		repoSeq: 3,
		status:  model.RepoStatus{Name: "repo-a", Path: "/tmp/repo-a", Branch: "latest-pull"},
	})
	if a.repoRefreshPending != 0 || a.repoRefreshing["/tmp/repo-a"] || a.repos[0].Branch != "latest-pull" {
		t.Fatalf("repoSeq=3 完成后应归零状态并更新分支: pending=%d refreshing=%v branch=%q", a.repoRefreshPending, a.repoRefreshing["/tmp/repo-a"], a.repos[0].Branch)
	}

	// 3. 仅 repoPulling 状态下卡片仍显示 spinner，批量 pullAllDone 清空所有 repoPulling
	a.repoRefreshing["/tmp/repo-a"] = false
	a.repoPulling["/tmp/repo-a"] = true
	if card := a.renderCard(a.repos[0], false); !strings.Contains(card, a.spinner.View()) {
		t.Fatalf("仅 repoPulling 为 true 时卡片应展示加载动画: %q", card)
	}
	if cmdPullAll := a.handleHomeGitAction("F", a.repos); cmdPullAll == nil || !a.repoPulling["/tmp/repo-b"] {
		t.Fatalf("按 F 应标记所有仓库为 repoPulling: %v", a.repoPulling)
	}
	_ = a.handlePullAllDone(pullAllDoneMsg{completed: 2})
	if len(a.repoPulling) != 0 {
		t.Fatalf("handlePullAllDone 后 repoPulling 应清空: %v", a.repoPulling)
	}
}
