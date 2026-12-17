package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Fairfarren/peekgit/internal/config"
	"github.com/Fairfarren/peekgit/internal/gitcli"
	"github.com/Fairfarren/peekgit/internal/model"
	ghprovider "github.com/Fairfarren/peekgit/internal/provider/github"
	"github.com/Fairfarren/peekgit/internal/workspace"
	tea "github.com/charmbracelet/bubbletea"
)

func newTestApp() *App {
	a := New(config.Config{Global: config.GlobalConfig{Workspaces: map[string][]string{"default": {"/tmp"}}}, IntervalSec: 300, Concurrency: 1, NoGitHub: true})
	a.git = gitcli.NewWithExecutor(mockGitExecForTest{})
	a.width = 120
	a.height = 40
	a.repos = []model.RepoStatus{
		{Name: "repo-a", Path: "/tmp/repo-a", Branch: "main", Sync: model.SyncSynced},
		{Name: "repo-b", Path: "/tmp/repo-b", Branch: "dev", Sync: model.SyncAhead, Ahead: 2},
		{Name: "repo-c", Path: "/tmp/repo-c", Branch: "feat", Sync: model.SyncBehind, Behind: 1},
	}
	a.recomputeGrid()
	return a
}

func TestUpdateWindowSize(t *testing.T) {
	a := newTestApp()
	_, _ = a.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	if a.width != 80 || a.height != 20 {
		t.Fatalf("size not updated")
	}
}

func TestUpdateHomeNavigation(t *testing.T) {
	a := newTestApp()
	_, _ = a.updateHome(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if a.selectedIndex == 0 {
		t.Fatalf("expected moved")
	}
	_, _ = a.updateHome(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if a.selectedIndex != 0 {
		t.Fatalf("expected back to zero")
	}
}

func TestUpdateHomeEnterToDetail(t *testing.T) {
	a := newTestApp()
	_, cmd := a.updateHome(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if a.screen != screenDetail {
		t.Fatalf("expected detail screen")
	}
	if cmd == nil {
		t.Fatalf("expected load command")
	}
}

func TestUpdateHomeEmptyListBackToWorkspaces(t *testing.T) {
	a := newTestApp()
	a.screen = screenHome
	a.repos = nil
	a.filterMode = true
	a.filterText = "repo"

	_, _ = a.updateHome(tea.KeyMsg{Type: tea.KeyEsc})
	if a.screen != screenWorkspaces {
		t.Fatalf("expected workspaces screen")
	}
	if a.filterMode {
		t.Fatalf("expected filter mode off")
	}
	if a.filterText != "" {
		t.Fatalf("expected empty filter text")
	}

	a.screen = screenHome
	a.filterMode = true
	a.filterText = "repo"
	_, _ = a.updateHome(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if a.screen != screenWorkspaces {
		t.Fatalf("expected workspaces screen on q")
	}
}

func TestUpdateHomeWorkspaceModeQQuits(t *testing.T) {
	a := newTestApp()
	a.cfg.WorkspaceMode = true
	a.screen = screenHome

	_, cmd := a.updateHome(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatalf("expected quit command")
	}
}

func TestUpdateFilterInput(t *testing.T) {
	a := newTestApp()
	a.filterMode = true
	_, _ = a.updateFilterInput(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	_, _ = a.updateFilterInput(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if a.filterText != "re" {
		t.Fatalf("filter=%s", a.filterText)
	}
	_, _ = a.updateFilterInput(tea.KeyMsg{Type: tea.KeyBackspace})
	if a.filterText != "r" {
		t.Fatalf("filter=%s", a.filterText)
	}
	_, _ = a.updateFilterInput(tea.KeyMsg{Type: tea.KeyEsc})
	if a.filterMode {
		t.Fatalf("expected filter end")
	}
}

func TestUpdateDetailTabSwitch(t *testing.T) {
	a := newTestApp()
	a.screen = screenDetail
	a.detailTab = tabPR
	_, _ = a.updateDetail(tea.KeyMsg{Type: tea.KeyTab})
	if a.detailTab != tabIssue {
		t.Fatalf("tab=%v", a.detailTab)
	}
	_, _ = a.updateDetail(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if a.detailTab != tabPR {
		t.Fatalf("tab=%v", a.detailTab)
	}
}

func TestUpdateDetailBackHome(t *testing.T) {
	a := newTestApp()
	a.screen = screenDetail
	_, _ = a.updateDetail(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if a.screen != screenHome {
		t.Fatalf("expected home")
	}
}

func TestViewsNotEmpty(t *testing.T) {
	a := newTestApp()
	if a.viewHome() == "" {
		t.Fatalf("home empty")
	}
	a.screen = screenDetail
	if a.viewDetail() == "" {
		t.Fatalf("detail empty")
	}
	a.screen = screenDiff
	a.diffViewport.SetContent("diff")
	if a.viewDiff() == "" {
		t.Fatalf("diff empty")
	}
}

func TestViewHomeMultiColumnCardsStayInSameRow(t *testing.T) {
	a := newTestApp()
	a.width = 120
	a.recomputeGrid()

	view := a.viewHome()
	lines := strings.Split(view, "\n")

	hasSameLine := false
	for _, line := range lines {
		if strings.Contains(line, "repo-a") && strings.Contains(line, "repo-b") {
			hasSameLine = true
			break
		}
	}

	if !hasSameLine {
		t.Fatalf("expected repo-a and repo-b to render in the same visual row, view:\n%s", view)
	}
}

func TestUpdateDetailPRAndIssueCursorMove(t *testing.T) {
	a := newTestApp()
	a.screen = screenDetail
	a.prList = []model.PullRequestItem{{Number: 1}, {Number: 2}}
	a.issues = []model.IssueItem{{Number: 1}, {Number: 2}}

	a.detailTab = tabPR
	_, _ = a.updateDetail(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if a.detailPRIdx != 1 {
		t.Fatalf("pr idx=%d", a.detailPRIdx)
	}

	a.detailTab = tabIssue
	_, _ = a.updateDetail(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if a.detailISIdx != 1 {
		t.Fatalf("issue idx=%d", a.detailISIdx)
	}
}

func TestUpdateDiffQBackToDetail(t *testing.T) {
	a := newTestApp()
	a.screen = screenDiff
	a.diffSourceScreen = screenDetail
	_, _ = a.updateDiff(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if a.screen != screenDetail {
		t.Fatalf("expected detail")
	}
}

func TestRemoteLoadedMsgUpdatesRepoCounters(t *testing.T) {
	a := newTestApp()
	a.selectedIndex = 0

	prCount := 2
	issueCount := 3
	_, _ = a.Update(remoteLoadedMsg{
		repoPath:  "/tmp/repo-a",
		prs:       []model.PullRequestItem{{Number: 1}, {Number: 2}},
		issues:    []model.IssueItem{{Number: 10}, {Number: 11}, {Number: 12}},
		prOpen:    &prCount,
		issueOpen: &issueCount,
	})

	if a.repos[0].PROpen == nil || *a.repos[0].PROpen != 2 {
		t.Fatalf("pr open not updated, got=%v", a.repos[0].PROpen)
	}
	if a.repos[0].IssueOpen == nil || *a.repos[0].IssueOpen != 3 {
		t.Fatalf("issue open not updated, got=%v", a.repos[0].IssueOpen)
	}
}

func TestViewHomeLoadingKeepsExistingCardsVisible(t *testing.T) {
	a := newTestApp()
	a.loading = true
	view := a.viewHome()
	if !strings.Contains(view, "刷新中...") {
		t.Fatalf("expected loading text")
	}
	if !strings.Contains(view, "repo-a") {
		t.Fatalf("expected existing cards to remain visible when loading")
	}
}

func TestRepoRefreshDoneMsgUpdatesOnlyTargetRepo(t *testing.T) {
	a := newTestApp()
	a.refreshSeq = 3
	a.repoRefreshing["/tmp/repo-a"] = true
	a.repoRefreshing["/tmp/repo-b"] = true
	a.repoRefreshPending = 2
	a.loading = true

	_, _ = a.Update(repoRefreshDoneMsg{
		seq: 3,
		status: model.RepoStatus{
			Name:   "repo-a",
			Path:   "/tmp/repo-a",
			Branch: "main",
			Sync:   model.SyncBehind,
			Behind: 2,
		},
	})

	if a.repos[0].Sync != model.SyncBehind || a.repos[0].Behind != 2 {
		t.Fatalf("expected repo-a to be updated independently")
	}
	if a.repos[1].Sync != model.SyncAhead || a.repos[1].Ahead != 2 {
		t.Fatalf("expected repo-b to keep previous state")
	}
	if a.repoRefreshing["/tmp/repo-a"] {
		t.Fatalf("expected repo-a refreshing state to be false")
	}
	if !a.repoRefreshing["/tmp/repo-b"] {
		t.Fatalf("expected repo-b refreshing state to stay true")
	}
	if !a.loading {
		t.Fatalf("expected loading to stay true while pending repos exist")
	}
}

func TestViewDiffKeepsFooterOnTinyHeight(t *testing.T) {
	a := newTestApp()
	a.screen = screenDiff
	a.height = 6
	a.diffContent = strings.Repeat("line\n", 20)
	a.diffViewport.SetContent(a.diffContent)

	view := a.viewDiff()
	lines := strings.Split(view, "\n")

	if len(lines) > a.height {
		t.Fatalf("expected rendered lines <= height, got %d > %d", len(lines), a.height)
	}
	if !strings.Contains(lines[len(lines)-1], "q") || !strings.Contains(lines[len(lines)-1], "返回") {
		t.Fatalf("expected footer help on last line")
	}
}

func TestViewHomeTinyHeightHidesCards(t *testing.T) {
	a := newTestApp()
	a.height = 3

	view := a.viewHome()
	lines := strings.Split(view, "\n")

	if len(lines) > a.height {
		t.Fatalf("expected rendered lines <= height, got %d > %d", len(lines), a.height)
	}
	if strings.Contains(view, "repo-a") {
		t.Fatalf("expected cards to be hidden on tiny height")
	}
	if !strings.Contains(lines[len(lines)-1], "q/ESC") && !strings.Contains(lines[len(lines)-1], "q") {
		t.Fatalf("expected footer help on last line")
	}
}

func TestViewWorkspacesTinyHeightHidesCards(t *testing.T) {
	a := newTestApp()
	a.height = 4

	view := a.viewWorkspaces()
	lines := strings.Split(view, "\n")

	if len(lines) > a.height {
		t.Fatalf("expected rendered lines <= height, got %d > %d", len(lines), a.height)
	}
	if strings.Contains(view, "default") {
		t.Fatalf("expected workspace cards to be hidden on tiny height")
	}
	if !strings.Contains(lines[len(lines)-1], "q") && !strings.Contains(lines[len(lines)-1], "退出") {
		t.Fatalf("expected footer help on last line, got: %s", lines[len(lines)-1])
	}
}

func TestUpdateWorkspacesSwitchTabsAndEnterOnlyWorkspace(t *testing.T) {
	a := newTestApp()
	a.screen = screenWorkspaces

	_, cmd := a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if a.startTab != startTabPR {
		t.Fatalf("expected start tab PR, got %v", a.startTab)
	}
	if cmd != nil {
		t.Fatalf("expected no command in unauthenticated mode")
	}

	_, _ = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if a.screen != screenWorkspaces {
		t.Fatalf("expected still workspaces screen when press enter on PR tab")
	}

	_, _ = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if a.startTab != startTabWorkspace {
		t.Fatalf("expected workspace tab, got %v", a.startTab)
	}

	_, cmd = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if a.screen != screenHome {
		t.Fatalf("expected enter to switch to home on workspace tab")
	}
	if cmd == nil {
		t.Fatalf("expected refresh command when enter workspace")
	}
}

func TestUpdateWorkspacesRefreshRemoteTabsWithR(t *testing.T) {
	a := newTestApp()
	a.screen = screenWorkspaces
	t.Setenv("GITHUB_TOKEN", "test-token")
	a.gh = ghprovider.New(context.Background(), false)

	_, _ = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	_, cmd := a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if cmd == nil || !a.workspaceChecking["default"] {
		t.Fatalf("工作区页签按 r 应触发工作区检查")
	}
	a.workspaces = nil
	_, cmdEmpty := a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if cmdEmpty != nil {
		t.Fatalf("无工作区时按 r 不应生成刷新命令")
	}

	_, _ = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	if a.startTab != startTabPR {
		t.Fatalf("expected PR tab")
	}
	now := time.Now()
	_, cmd = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if cmd == nil {
		t.Fatalf("expected refresh command on PR tab")
	}
	if !a.startLoading {
		t.Fatalf("expected startLoading=true after pressing r on PR tab")
	}
	if !a.startRefreshNoticeUntil.After(now) {
		t.Fatalf("expected refresh notice deadline to be set in future")
	}

	a.startLoading = false
	_, _ = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	if a.startTab != startTabIssue {
		t.Fatalf("expected Issues tab")
	}
	_, cmd = a.updateWorkspaces(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if cmd == nil {
		t.Fatalf("expected refresh command on Issues tab")
	}
	if !a.startRefreshNoticeUntil.After(now) {
		t.Fatalf("expected refresh notice deadline to be updated on issues tab")
	}
}

func TestViewWorkspacesRendersStartupTabs(t *testing.T) {
	a := newTestApp()
	a.screen = screenWorkspaces
	a.startTab = startTabIssue

	view := a.viewWorkspaces()
	if !strings.Contains(view, "workspace") || !strings.Contains(view, "pr") || !strings.Contains(view, "issues") {
		t.Fatalf("expected startup tabs in workspace view, got:\n%s", view)
	}
}

func TestViewWorkspacesHelpTextDependsOnTab(t *testing.T) {
	a := newTestApp()
	a.screen = screenWorkspaces

	a.startTab = startTabWorkspace
	workspaceView := a.viewWorkspaces()
	if !strings.Contains(workspaceView, "Enter") || !strings.Contains(workspaceView, "进入") {
		t.Fatalf("expected workspace help to contain enter action")
	}
	if strings.Contains(workspaceView, "r") && strings.Contains(workspaceView, "刷新") {
		t.Fatalf("did not expect workspace help to contain remote refresh hint")
	}

	a.startTab = startTabPR
	prView := a.viewWorkspaces()
	if !strings.Contains(prView, "r") || !strings.Contains(prView, "刷新") {
		t.Fatalf("expected pr help to contain refresh hint")
	}
	if strings.Contains(prView, "Enter") && strings.Contains(prView, "进入") {
		t.Fatalf("did not expect pr help to contain workspace enter hint")
	}

	a.startTab = startTabIssue
	issueView := a.viewWorkspaces()
	if !strings.Contains(issueView, "r") || !strings.Contains(issueView, "刷新") {
		t.Fatalf("expected issues help to contain refresh hint")
	}
	if strings.Contains(issueView, "Enter") && strings.Contains(issueView, "进入") {
		t.Fatalf("did not expect issues help to contain workspace enter hint")
	}
}

func TestViewWorkspacesPRShowsRefreshingIndicatorWhenLoadingWithData(t *testing.T) {
	a := newTestApp()
	t.Setenv("GITHUB_TOKEN", "test-token")
	a.gh = ghprovider.New(context.Background(), false)
	a.screen = screenWorkspaces
	a.startTab = startTabPR
	a.startLoading = true
	a.startPRs = []model.AccountPullRequestItem{{
		Number:     11,
		Title:      "my-pr",
		RepoFull:   "o/r",
		UpdatedAt:  time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC),
		StateLabel: "OPEN",
		CIStatus:   "SUCCESS",
	}}

	view := a.viewWorkspaces()
	if !strings.Contains(view, "刷新中") {
		t.Fatalf("expected visible refreshing indicator when loading with existing PR data")
	}
}

func TestViewWorkspacesPRShowsRefreshTriggeredIndicatorWhenRequestSent(t *testing.T) {
	a := newTestApp()
	t.Setenv("GITHUB_TOKEN", "test-token")
	a.gh = ghprovider.New(context.Background(), false)
	a.screen = screenWorkspaces
	a.startTab = startTabPR
	a.startLoading = false
	a.startRefreshNoticeUntil = time.Now().Add(2 * time.Second)
	a.startPRs = []model.AccountPullRequestItem{{
		Number:     11,
		Title:      "my-pr",
		RepoFull:   "o/r",
		UpdatedAt:  time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC),
		StateLabel: "OPEN",
		CIStatus:   "SUCCESS",
	}}

	view := a.viewWorkspaces()
	if !strings.Contains(view, "已触发刷新") {
		t.Fatalf("expected visible refresh-triggered indicator after pressing r")
	}
}

func TestViewWorkspacesIssueShowsRefreshingIndicatorWhenLoadingWithData(t *testing.T) {
	a := newTestApp()
	t.Setenv("GITHUB_TOKEN", "test-token")
	a.gh = ghprovider.New(context.Background(), false)
	a.screen = screenWorkspaces
	a.startTab = startTabIssue
	a.startLoading = true
	a.startIssues = []model.AccountIssueItem{{
		Number:       21,
		Title:        "my-issue",
		RepoFull:     "o/r",
		UpdatedAt:    time.Date(2026, time.January, 4, 0, 0, 0, 0, time.UTC),
		StateLabel:   "OPEN | 我创建",
		CreatedByMe:  true,
		AssignedToMe: false,
	}}

	view := a.viewWorkspaces()
	if !strings.Contains(view, "刷新中") {
		t.Fatalf("expected visible refreshing indicator when loading with existing issue data")
	}
}

func TestRenderStartIssueLinesUsesTableLayout(t *testing.T) {
	a := newTestApp()
	t.Setenv("GITHUB_TOKEN", "test-token")
	a.gh = ghprovider.New(context.Background(), false)
	a.startIssues = []model.AccountIssueItem{{
		Number:    78,
		Title:     "T022: Fix static loading spinner (Completed)",
		Labels:    []string{"bug"},
		UpdatedAt: time.Now().Add(-14*time.Hour - 2*time.Minute),
	}}

	lines := a.renderStartIssueLines([]string{"header"})
	rendered := strings.Join(lines, "\n")
	if !strings.Contains(rendered, "ID") || !strings.Contains(rendered, "TITLE") || !strings.Contains(rendered, "LABELS") || !strings.Contains(rendered, "UPDATED") {
		t.Fatalf("expected issue table header, got=%s", rendered)
	}
	if !strings.Contains(rendered, "#78") || !strings.Contains(rendered, "bug") {
		t.Fatalf("expected issue row content, got=%s", rendered)
	}
	if !strings.Contains(rendered, "about 14 hours ago") {
		t.Fatalf("expected relative time in issue row, got=%s", rendered)
	}
}

func TestRenderStartPRLinesUsesTableLayout(t *testing.T) {
	a := newTestApp()
	t.Setenv("GITHUB_TOKEN", "test-token")
	a.gh = ghprovider.New(context.Background(), false)
	a.startPRs = []model.AccountPullRequestItem{{
		Number:     11,
		Title:      "my-pr",
		RepoFull:   "o/r",
		UpdatedAt:  time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC),
		StateLabel: "OPEN",
		CIStatus:   "SUCCESS",
	}}

	lines := a.renderStartPRLines([]string{"header"})
	rendered := strings.Join(lines, "\n")
	if !strings.Contains(rendered, "ID") || !strings.Contains(rendered, "TITLE") || !strings.Contains(rendered, "LABELS") || !strings.Contains(rendered, "UPDATED") {
		t.Fatalf("expected PR table header, got=%s", rendered)
	}
	if !strings.Contains(rendered, "#11") || !strings.Contains(rendered, "CI:") {
		t.Fatalf("expected PR row content, got=%s", rendered)
	}
}

func TestRenderStartPRLinesSelectedRowDoesNotShift(t *testing.T) {
	a := newTestApp()
	t.Setenv("GITHUB_TOKEN", "test-token")
	a.gh = ghprovider.New(context.Background(), false)
	a.startPRs = []model.AccountPullRequestItem{
		{Number: 11, Title: "first", RepoFull: "o/r", UpdatedAt: time.Now().Add(-2 * time.Hour), StateLabel: "OPEN", CIStatus: "SUCCESS"},
		{Number: 12, Title: "second", RepoFull: "o/r", UpdatedAt: time.Now().Add(-3 * time.Hour), StateLabel: "OPEN", CIStatus: "SUCCESS"},
	}
	a.startPRIdx = 0

	lines := a.renderStartPRLines([]string{"header"})
	rendered := strings.Join(lines, "\n")
	if !strings.Contains(rendered, "  #11") || !strings.Contains(rendered, "  #12") {
		t.Fatalf("expected identical left padding for selected and non-selected rows, got=%s", rendered)
	}
}

func TestViewDiffUltraTinyHeightKeepsFooter(t *testing.T) {
	a := newTestApp()
	a.screen = screenDiff
	a.diffContent = strings.Repeat("line\n", 20)
	a.diffViewport.SetContent(a.diffContent)

	for _, h := range []int{1, 2} {
		a.height = h
		view := a.viewDiff()
		lines := strings.Split(view, "\n")

		if len(lines) > h {
			t.Fatalf("height=%d expected rendered lines <= height, got %d", h, len(lines))
		}
		if !strings.Contains(lines[len(lines)-1], "q") && !strings.Contains(lines[len(lines)-1], "返回") {
			t.Fatalf("height=%d expected footer help on last line", h)
		}
	}
}

func TestCalculateScrollWindowBoundaries(t *testing.T) {
	start, end := calculateScrollWindow(10, 0, 3)
	if start != 0 || end != 3 {
		t.Fatalf("first-item boundary failed: got (%d,%d)", start, end)
	}

	start, end = calculateScrollWindow(10, 5, 3)
	if start != 4 || end != 7 {
		t.Fatalf("center window failed: got (%d,%d)", start, end)
	}

	start, end = calculateScrollWindow(10, 9, 3)
	if start != 7 || end != 10 {
		t.Fatalf("last-item boundary failed: got (%d,%d)", start, end)
	}
}

func TestViewDetailTinyHeightKeepsFooter(t *testing.T) {
	a := newTestApp()
	a.screen = screenDetail
	a.detailTab = tabPR
	a.height = 2
	a.prList = []model.PullRequestItem{{Number: 1, Title: "pr-1", Author: "u"}}

	view := a.viewDetail()
	lines := strings.Split(view, "\n")

	if len(lines) > a.height {
		t.Fatalf("expected rendered lines <= height, got %d > %d", len(lines), a.height)
	}
	if !strings.Contains(lines[len(lines)-1], "diff") {
		t.Fatalf("expected detail footer help on last line")
	}
}

func TestViewHomeAndWorkspacesSafeWhenColumnsZero(t *testing.T) {
	a := newTestApp()
	a.columns = 0

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("expected no panic when columns is zero: %v", r)
		}
	}()

	_ = a.viewHome()
	_ = a.viewWorkspaces()
}

func TestWorkspaceCheckDoneMsgOnlyUpdatesTargetWorkspace(t *testing.T) {
	a := New(config.Config{
		Global:      config.GlobalConfig{Workspaces: map[string][]string{"ws-a": {"/tmp"}, "ws-b": {"/tmp"}}},
		IntervalSec: 300,
		Concurrency: 1,
		NoGitHub:    true,
	})

	a.workspaceHasUpdate["ws-a"] = false
	a.workspaceHasUpdate["ws-b"] = true
	a.workspaceChecking["ws-a"] = true
	a.workspaceChecking["ws-b"] = true

	_, _ = a.Update(workspaceCheckDoneMsg{workspace: "ws-a", hasUpdate: true})

	if !a.workspaceHasUpdate["ws-a"] {
		t.Fatalf("expected ws-a update flag to be true")
	}
	if !a.workspaceHasUpdate["ws-b"] {
		t.Fatalf("expected ws-b update flag to remain true")
	}
	if a.workspaceChecking["ws-a"] {
		t.Fatalf("expected ws-a checking to be false after completion")
	}
	if !a.workspaceChecking["ws-b"] {
		t.Fatalf("expected ws-b checking state to remain unchanged")
	}
}

func TestWorkspaceCheckCmdStartsOnlyIdleWorkspaceChecks(t *testing.T) {
	a := New(config.Config{
		Global:      config.GlobalConfig{Workspaces: map[string][]string{"ws-a": {"/tmp"}, "ws-b": {"/tmp"}}},
		IntervalSec: 300,
		Concurrency: 1,
		NoGitHub:    true,
	})

	a.workspaceChecking["ws-a"] = true
	a.workspaceChecking["ws-b"] = false

	cmd := a.workspaceCheckCmd()
	if cmd == nil {
		t.Fatalf("expected command to start checks for idle workspaces")
	}
	if !a.workspaceChecking["ws-a"] {
		t.Fatalf("expected ws-a checking state to remain true")
	}
	if !a.workspaceChecking["ws-b"] {
		t.Fatalf("expected ws-b checking state to become true")
	}
}

func TestRefreshAllCmdClearsReposWhenWorkspaceSwitched(t *testing.T) {
	a := New(config.Config{
		Global: config.GlobalConfig{Workspaces: map[string][]string{
			"ws-a": {"/tmp"},
			"ws-b": {"/tmp"},
		}},
		IntervalSec: 300,
		Concurrency: 1,
		NoGitHub:    true,
	})

	a.reposWorkspace = "ws-a"
	a.repos = []model.RepoStatus{{Name: "old", Path: "/tmp/old", Sync: model.SyncSynced}}
	a.selectedWsIndex = 1

	cmd := a.refreshAllCmd()

	if cmd == nil {
		t.Fatalf("expected refresh command")
	}
	if len(a.repos) != 0 {
		t.Fatalf("expected stale repos to be cleared when switching workspace")
	}
}

func TestRefreshDoneMsgDeduplicatesReposByPath(t *testing.T) {
	a := newTestApp()
	a.refreshSeq = 5
	a.repos = nil

	_, cmd := a.Update(refreshDoneMsg{
		seq: 5,
		repos: []workspace.RepoDir{
			{Name: "repo-1", Path: "/tmp/repo-1"},
			{Name: "repo-1-dup", Path: "/tmp/repo-1"},
		},
	})

	if cmd == nil {
		t.Fatalf("expected follow-up refresh commands")
	}
	if len(a.repos) != 1 {
		t.Fatalf("expected duplicate paths to be deduplicated, got %d", len(a.repos))
	}
	if a.repoRefreshPending != 1 {
		t.Fatalf("expected pending count to match deduplicated repos, got %d", a.repoRefreshPending)
	}
}

func TestConfigReloadedMsgAppliesConfigAndKeepsSelectedWorkspace(t *testing.T) {
	a := New(config.Config{
		Global: config.GlobalConfig{Workspaces: map[string][]string{
			"ws-a": {"/tmp"},
			"ws-b": {"/tmp"},
		}},
		IntervalSec: 300,
		Concurrency: 1,
		NoGitHub:    true,
	})
	a.screen = screenWorkspaces
	a.selectedWsIndex = 1 // ws-b

	_, cmd := a.Update(configReloadedMsg{
		global: config.GlobalConfig{Workspaces: map[string][]string{
			"ws-b": {"/tmp"},
			"ws-c": {"/tmp"},
		}},
	})

	if cmd == nil {
		t.Fatalf("expected workspace check cmd after config reload")
	}
	if len(a.workspaces) != 2 || a.workspaces[0] != "ws-b" || a.workspaces[1] != "ws-c" {
		t.Fatalf("unexpected workspace list: %+v", a.workspaces)
	}
	if a.selectedWsIndex != 0 {
		t.Fatalf("expected selection to stay on ws-b, got index=%d", a.selectedWsIndex)
	}
}

func TestConfigReloadedMsgUnchangedDoesNotTriggerRefresh(t *testing.T) {
	a := New(config.Config{
		Global: config.GlobalConfig{Workspaces: map[string][]string{
			"default": {"/tmp"},
		}},
		IntervalSec: 300,
		Concurrency: 1,
		NoGitHub:    true,
	})
	a.screen = screenHome

	_, cmd := a.Update(configReloadedMsg{
		global: config.GlobalConfig{Workspaces: map[string][]string{
			"default": {"/tmp"},
		}},
	})

	if cmd != nil {
		t.Fatalf("expected nil cmd when config unchanged")
	}
}
