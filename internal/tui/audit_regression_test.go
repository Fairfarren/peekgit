package tui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fairfarren/peekgit/internal/config"
	"github.com/Fairfarren/peekgit/internal/gitcli"
	"github.com/Fairfarren/peekgit/internal/model"
	ghprovider "github.com/Fairfarren/peekgit/internal/provider/github"
	tea "github.com/charmbracelet/bubbletea"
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
