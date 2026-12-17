package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Fairfarren/peekgit/internal/config"
	"github.com/Fairfarren/peekgit/internal/gitcli"
	"github.com/Fairfarren/peekgit/internal/model"
	ghprovider "github.com/Fairfarren/peekgit/internal/provider/github"
	"github.com/Fairfarren/peekgit/internal/workspace"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	cardMinWidth           = 44
	cardGap                = 2
	configWatchIntervalSec = 2
)

type screen int

const (
	screenWorkspaces screen = iota
	screenHome
	screenDetail
	screenDiff
)

type tab int

const (
	tabPR tab = iota
	tabIssue
)

type startTab int

const (
	startTabWorkspace startTab = iota
	startTabPR
	startTabIssue
)

type refreshDoneMsg struct {
	seq   int
	repos []workspace.RepoDir
	err   error
}

type repoRefreshDoneMsg struct {
	seq    int
	status model.RepoStatus
}

type remoteLoadedMsg struct {
	repoPath  string
	prs       []model.PullRequestItem
	issues    []model.IssueItem
	remoteErr string
	prOpen    *int
	issueOpen *int
}

type diffLoadedMsg struct {
	seq     int
	content string
	files   []FileDiff
	err     error
}

type browserErrMsg struct {
	err error
}

type pullDoneMsg struct {
	repoPath string
	err      error
}

type pullAllDoneMsg struct {
	completed int
	failed    int
	lastErr   error
}

type tickMsg time.Time

type workspaceCheckDoneMsg struct {
	workspace string
	hasUpdate bool
}

type configWatchTickMsg time.Time

type configReloadedMsg struct {
	global config.GlobalConfig
	err    error
}

type accountRemoteLoadedMsg struct {
	prs      []model.AccountPullRequestItem
	items    []model.AccountIssueItem
	prErr    string
	issueErr string
}

type App struct {
	cfg    config.Config
	git    *gitcli.CLI
	gh     *ghprovider.Client
	width  int
	height int

	repos         []model.RepoStatus
	selectedIndex int
	columns       int
	cardWidth     int
	refreshSeq    int

	workspaces         []string
	reposWorkspace     string
	workspaceCounts    map[string]int
	workspaceHasUpdate map[string]bool
	workspaceChecking  map[string]bool
	selectedWsIndex    int
	repoRefreshing     map[string]bool
	repoRefreshPending int

	startTab                startTab
	startPRs                []model.AccountPullRequestItem
	startIssues             []model.AccountIssueItem
	startPRIdx              int
	startIssueIdx           int
	startLoading            bool
	startPRErr              string
	startIssueErr           string
	startRefreshNoticeUntil time.Time

	filterMode bool
	filterText string

	screen           screen
	diffSourceScreen screen
	detailTab        tab
	detailPRIdx      int
	detailISIdx      int
	detailLoading    bool
	prList           []model.PullRequestItem
	issues           []model.IssueItem
	remoteErr        string

	diffViewport viewport.Model
	diffContent  string
	diffLoading  bool
	diffSeq      int
	diffSearch   string
	searchMode   bool
	searchInput  string
	matches      []int
	matchIdx     int

	// Split diff view state
	diffTree       *DiffTree
	diffFileIdx    int
	diffFocusLeft  bool
	diffLeftOffset int
	loading        bool
	errText        string
	refreshLimiter chan struct{}
	spinner        spinner.Model
}

func New(cfg config.Config) *App {
	wsKeys := sortedWorkspaceKeys(cfg.Global.Workspaces)
	wsCounts := calcWorkspaceCounts(cfg.Global.Workspaces, wsKeys)
	if cfg.WorkspaceMode && len(wsKeys) > 0 {
		repos, _ := scanWorkspaceReposFn(cfg, nil)
		wsCounts = map[string]int{wsKeys[0]: len(repos)}
	}

	initialScreen := screenWorkspaces
	if cfg.WorkspaceMode {
		initialScreen = screenHome
	}

	app := &App{
		cfg:                cfg,
		git:                gitcli.New(),
		gh:                 ghprovider.New(context.Background(), cfg.NoGitHub),
		screen:             initialScreen,
		detailTab:          tabPR,
		columns:            1,
		cardWidth:          cardMinWidth,
		loading:            false, // Not loading initially, wait for enter
		matchIdx:           -1,
		remoteErr:          "",
		searchMode:         false,
		workspaces:         wsKeys,
		workspaceCounts:    wsCounts,
		workspaceHasUpdate: make(map[string]bool),
		workspaceChecking:  make(map[string]bool),
		repoRefreshing:     make(map[string]bool),
		startTab:           startTabWorkspace,
		diffTree:           &DiffTree{},
		diffFileIdx:        0,
		diffFocusLeft:      true,
		diffLeftOffset:     0,
	}

	limiterSize := max(1, cfg.Concurrency)
	app.refreshLimiter = make(chan struct{}, limiterSize)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = loadingStyle
	app.spinner = sp

	return app
}

func (a *App) Init() tea.Cmd {
	cmds := []tea.Cmd{tickCmd(a.cfg.IntervalSec), a.spinner.Tick}
	if !a.cfg.WorkspaceMode {
		cmds = append(cmds, configWatchTickCmd(), a.workspaceCheckCmd())
	} else if len(a.workspaces) > 0 {
		cmds = append(cmds, a.refreshAllCmd())
	}
	if a.gh.Authenticated() {
		a.startLoading = true
		cmds = append(cmds, a.loadAccountRemoteCmd())
	}
	return tea.Batch(cmds...)
}

var scheduleTick = tea.Tick
var currentTime = time.Now

func tickMsgFunc(t time.Time) tea.Msg {
	return tickMsg(t)
}

func tickCmd(intervalSec int) tea.Cmd {
	return scheduleTick(time.Duration(intervalSec)*time.Second, tickMsgFunc)
}

func configWatchTickMsgFunc(t time.Time) tea.Msg {
	return configWatchTickMsg(t)
}

func configWatchTickCmd() tea.Cmd {
	return scheduleTick(time.Duration(configWatchIntervalSec)*time.Second, configWatchTickMsgFunc)
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if cmd, ok := a.handleLifecycleMsg(msg); ok {
		return a, cmd
	}
	if cmd, ok := a.handleGitMsg(msg); ok {
		return a, cmd
	}
	if cmd, ok := a.handleAccountAndWorkspaceMsg(msg); ok {
		return a, cmd
	}
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		return a.handleKeyMsg(keyMsg)
	}
	return a, nil
}

func (a *App) handleLifecycleMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case spinner.TickMsg:
		var cmd tea.Cmd
		a.spinner, cmd = a.spinner.Update(msg)
		return cmd, true
	case tea.WindowSizeMsg:
		a.width = m.Width
		a.height = m.Height
		a.recomputeGrid()
		a.syncDiffViewportSize()
		a.syncDiffLeftOffset()
		return nil, true
	case browserErrMsg:
		a.errText = "打开链接失败: " + m.err.Error()
		return nil, true
	case tickMsg:
		return a.handleTick(), true
	case configWatchTickMsg:
		if a.cfg.WorkspaceMode {
			return nil, true
		}
		return tea.Batch(configWatchTickCmd(), a.reloadGlobalConfigCmd()), true
	case configReloadedMsg:
		return a.handleConfigReloaded(m), true
	}
	return nil, false
}

func (a *App) handleTick() tea.Cmd {
	cmds := []tea.Cmd{tickCmd(a.cfg.IntervalSec)}
	cmds = append(cmds, a.workspaceCheckCmd())
	if a.screen == screenHome && !a.loading {
		cmds = append(cmds, a.refreshAllCmd())
	}
	return tea.Batch(cmds...)
}

func (a *App) handleConfigReloaded(m configReloadedMsg) tea.Cmd {
	if m.err != nil {
		a.errText = "配置文件错误: " + m.err.Error()
		return nil
	}
	if reflect.DeepEqual(a.cfg.Global, m.global) {
		return nil
	}
	a.applyGlobalConfig(m.global)
	a.errText = ""

	cmds := make([]tea.Cmd, 0, 2)
	cmds = append(cmds, a.workspaceCheckCmd())
	if a.screen != screenWorkspaces {
		cmds = append(cmds, a.refreshAllCmd())
	}
	return tea.Batch(cmds...)
}

func (a *App) handleGitMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case refreshDoneMsg:
		return a.handleRefreshDone(m), true
	case repoRefreshDoneMsg:
		return a.handleRepoRefreshDone(m), true
	case remoteLoadedMsg:
		return a.handleRemoteLoaded(m), true
	case diffLoadedMsg:
		return a.handleDiffLoaded(m), true
	case pullDoneMsg:
		return a.handlePullDone(m), true
	case pullAllDoneMsg:
		return a.handlePullAllDone(m), true
	case lazygitDoneMsg:
		return a.handleLazygitDone(m), true
	}
	return nil, false
}

func (a *App) handleRefreshDone(m refreshDoneMsg) tea.Cmd {
	if m.seq != a.refreshSeq {
		return nil
	}
	if m.err != nil {
		a.loading = false
		a.repoRefreshPending = 0
		a.repoRefreshing = make(map[string]bool)
		a.errText = m.err.Error()
		return nil
	}

	a.errText = ""
	a.rebuildReposFromDirs(m.repos)
	cmds := a.triggerRepoRefreshes(m.seq)
	a.loading = a.repoRefreshPending > 0
	a.selectedIndex = clamp(a.selectedIndex, 0, max(0, len(a.filteredRepos())-1))
	a.recomputeGrid()
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (a *App) rebuildReposFromDirs(dirs []workspace.RepoDir) {
	repoDirs := dedupeRepoDirsByPath(dirs)
	existing := make(map[string]model.RepoStatus, len(a.repos))
	for _, repo := range a.repos {
		existing[repo.Path] = repo
	}

	nextRepos := make([]model.RepoStatus, 0, len(repoDirs))
	for _, repo := range repoDirs {
		if prev, ok := existing[repo.Path]; ok {
			prev.Name = repo.Name
			prev.Path = repo.Path
			nextRepos = append(nextRepos, prev)
			continue
		}
		nextRepos = append(nextRepos, model.RepoStatus{Name: repo.Name, Path: repo.Path, Sync: model.SyncUnknown})
	}
	slices.SortFunc(nextRepos, func(a, b model.RepoStatus) int { return cmp.Compare(a.Name, b.Name) })
	a.repos = nextRepos
}

func (a *App) triggerRepoRefreshes(seq int) []tea.Cmd {
	a.repoRefreshing = make(map[string]bool, len(a.repos))
	a.repoRefreshPending = 0
	cmds := make([]tea.Cmd, 0, len(a.repos))
	for _, repo := range a.repos {
		a.repoRefreshing[repo.Path] = true
		a.repoRefreshPending++
		cmds = append(cmds, a.refreshRepoCmd(seq, repo.Name, repo.Path))
	}
	return cmds
}

func (a *App) handleRepoRefreshDone(m repoRefreshDoneMsg) tea.Cmd {
	if m.seq != a.refreshSeq {
		return nil
	}
	a.updateRepoStatus(m.status)
	if a.repoRefreshing[m.status.Path] {
		a.repoRefreshing[m.status.Path] = false
		if a.repoRefreshPending > 0 {
			a.repoRefreshPending--
		}
	}
	if a.repoRefreshPending == 0 {
		a.loading = false
	}
	return nil
}

func (a *App) handleRemoteLoaded(m remoteLoadedMsg) tea.Cmd {
	if a.currentRepoPath() != m.repoPath {
		return nil
	}
	a.detailLoading = false
	a.prList = m.prs
	a.issues = m.issues
	a.remoteErr = m.remoteErr
	a.updateRepoOpenCounts(m.repoPath, m.prOpen, m.issueOpen)
	return nil
}

func (a *App) handleDiffLoaded(m diffLoadedMsg) tea.Cmd {
	if m.seq != a.diffSeq || a.screen != screenDiff {
		return nil
	}
	a.diffLoading = false
	if m.err != nil {
		a.errText = m.err.Error()
		return nil
	}
	a.errText = ""
	a.diffContent = m.content
	if len(m.files) > 0 {
		a.diffTree = BuildDiffTree(m.files)
	} else {
		a.diffTree = ParseDiff(m.content)
	}
	a.diffFileIdx = 0
	a.diffLeftOffset = 0
	a.diffFocusLeft = true
	a.syncDiffViewportSize()
	a.syncDiffLeftOffset()
	a.setDiffViewportInitialContent(m.content)
	a.setSearch(a.diffSearch)
	return nil
}

func (a *App) setDiffViewportInitialContent(fallbackContent string) {
	if a.diffTree != nil && len(a.diffTree.FileList) > 0 {
		a.updateDiffContent()
		return
	}
	a.diffViewport.SetContent(colorizeDiff(fallbackContent))
	a.diffViewport.GotoTop()
}

func (a *App) handlePullDone(m pullDoneMsg) tea.Cmd {
	a.repoRefreshing[m.repoPath] = false
	if m.err != nil {
		a.errText = "pull 失败: " + m.err.Error()
	} else {
		a.errText = ""
	}
	for _, repo := range a.repos {
		if repo.Path == m.repoPath {
			a.repoRefreshing[repo.Path] = true
			a.repoRefreshPending++
			return a.refreshRepoCmd(a.refreshSeq, repo.Name, repo.Path)
		}
	}
	return nil
}

func (a *App) handlePullAllDone(m pullAllDoneMsg) tea.Cmd {
	for path := range a.repoRefreshing {
		a.repoRefreshing[path] = false
	}
	if m.failed > 0 && m.lastErr != nil {
		a.errText = fmt.Sprintf("pull 完成: %d 成功, %d 失败 (%s)", m.completed, m.failed, m.lastErr.Error())
	} else {
		a.errText = ""
	}
	return a.refreshAllCmd()
}

func (a *App) handleLazygitDone(m lazygitDoneMsg) tea.Cmd {
	if m.err != nil {
		a.errText = fmt.Sprintf("lazygit 执行失败: %v", m.err)
	} else {
		a.errText = ""
	}
	return a.refreshAllCmd()
}

func (a *App) handleAccountAndWorkspaceMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch m := msg.(type) {
	case workspaceCheckDoneMsg:
		a.workspaceHasUpdate[m.workspace] = m.hasUpdate
		a.workspaceChecking[m.workspace] = false
		return nil, true
	case accountRemoteLoadedMsg:
		a.startLoading = false
		a.startPRs = m.prs
		a.startIssues = m.items
		a.startPRErr = m.prErr
		a.startIssueErr = m.issueErr
		a.startPRIdx = clamp(a.startPRIdx, 0, max(0, len(a.startPRs)-1))
		a.startIssueIdx = clamp(a.startIssueIdx, 0, max(0, len(a.startIssues)-1))
		return nil, true
	}
	return nil, false
}

func (a *App) handleKeyMsg(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	if a.searchMode {
		return a.updateSearchInput(m)
	}
	if a.filterMode {
		return a.updateFilterInput(m)
	}
	switch a.screen {
	case screenWorkspaces:
		return a.updateWorkspaces(m)
	case screenHome:
		return a.updateHome(m)
	case screenDetail:
		return a.updateDetail(m)
	case screenDiff:
		return a.updateDiff(m)
	}
	return a, nil
}

func (a *App) canRefreshAccountRemote() bool {
	return (a.startTab == startTabPR || a.startTab == startTabIssue) && a.gh.Authenticated()
}

func (a *App) handleWorkspaceRefresh() tea.Cmd {
	if a.startTab == startTabWorkspace {
		return a.workspaceCheckCmd()
	}
	if a.canRefreshAccountRemote() {
		a.gh.InvalidateAccount()
		a.startLoading = true
		a.startPRErr = ""
		a.startIssueErr = ""
		a.startRefreshNoticeUntil = currentTime().Add(2 * time.Second)
		return a.loadAccountRemoteCmd()
	}
	return nil
}

func (a *App) handleWorkspaceTabKey(key string) (tea.Cmd, bool) {
	switch key {
	case "tab":
		return a.switchStartTab(a.startTab + 1), true
	case "1":
		return a.switchStartTab(startTabWorkspace), true
	case "2":
		return a.switchStartTab(startTabPR), true
	case "3":
		return a.switchStartTab(startTabIssue), true
	case "r":
		return a.handleWorkspaceRefresh(), true
	}
	return nil, false
}

func (a *App) handleWorkspaceNavKey(key string) (tea.Cmd, bool) {
	switch key {
	case "left", "h":
		if a.startTab == startTabWorkspace {
			a.selectedWsIndex = moveIndex(a.selectedWsIndex, len(a.workspaces), a.columns, "left")
		} else {
			return a.switchStartTab(a.startTab - 1), true
		}
		return nil, true
	case "right", "l":
		if a.startTab == startTabWorkspace {
			a.selectedWsIndex = moveIndex(a.selectedWsIndex, len(a.workspaces), a.columns, "right")
		} else {
			return a.switchStartTab(a.startTab + 1), true
		}
		return nil, true
	case "up", "k":
		a.moveWorkspaceSelectionUp()
		return nil, true
	case "down", "j":
		a.moveWorkspaceSelectionDown()
		return nil, true
	}
	return nil, false
}

func (a *App) moveWorkspaceSelectionUp() {
	switch a.startTab {
	case startTabWorkspace:
		a.selectedWsIndex = moveIndex(a.selectedWsIndex, len(a.workspaces), a.columns, "up")
	case startTabPR:
		if a.startPRIdx > 0 {
			a.startPRIdx--
		}
	case startTabIssue:
		if a.startIssueIdx > 0 {
			a.startIssueIdx--
		}
	}
}

func (a *App) moveWorkspaceSelectionDown() {
	switch a.startTab {
	case startTabWorkspace:
		a.selectedWsIndex = moveIndex(a.selectedWsIndex, len(a.workspaces), a.columns, "down")
	case startTabPR:
		if a.startPRIdx < len(a.startPRs)-1 {
			a.startPRIdx++
		}
	case startTabIssue:
		if a.startIssueIdx < len(a.startIssues)-1 {
			a.startIssueIdx++
		}
	}
}

func (a *App) handleWorkspaceActionKey(key string) (tea.Cmd, bool) {
	switch key {
	case "o":
		return a.openWorkspaceTabCurrentURLCmd(), true
	case "d":
		if a.startTab == startTabPR && len(a.startPRs) > 0 {
			a.screen = screenDiff
			a.diffSourceScreen = screenWorkspaces
			a.diffLoading = true
			a.diffSeq++
			a.diffViewport = viewport.New(20, 5)
			a.syncDiffViewportSize()
			pr := a.startPRs[a.startPRIdx]
			return a.loadAccountPRDiffCmd(pr.RepoFull, pr.Number, a.diffSeq), true
		}
		return nil, true
	case " ", "enter":
		if a.startTab == startTabWorkspace && len(a.workspaces) > 0 {
			a.screen = screenHome
			a.selectedIndex = 0
			return a.refreshAllCmd(), true
		}
		return nil, true
	}
	return nil, false
}

func (a *App) updateWorkspaces(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "q" || key == "ctrl+c" {
		return a, tea.Quit
	}
	if cmd, ok := a.handleWorkspaceTabKey(key); ok {
		return a, cmd
	}
	if cmd, ok := a.handleWorkspaceNavKey(key); ok {
		return a, cmd
	}
	if cmd, ok := a.handleWorkspaceActionKey(key); ok {
		return a, cmd
	}
	return a, nil
}

func (a *App) updateFilterInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		a.filterMode = false
	case "enter":
		a.filterMode = false
	case "backspace":
		a.filterText = dropLastRune(a.filterText)
	default:
		if msg.Type == tea.KeyRunes {
			a.filterText += string(msg.Runes)
		}
	}
	a.recomputeGrid()
	return a, nil
}

func (a *App) updateSearchInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		a.searchMode = false
		a.searchInput = ""
	case "enter":
		a.searchMode = false
		a.diffSearch = a.searchInput
		a.setSearch(a.diffSearch)
	case "backspace":
		a.searchInput = dropLastRune(a.searchInput)
	default:
		if msg.Type == tea.KeyRunes {
			a.searchInput += string(msg.Runes)
		}
	}
	return a, nil
}

func (a *App) handleHomeExitKey() (tea.Model, tea.Cmd) {
	if a.cfg.WorkspaceMode {
		return a, tea.Quit
	}
	a.screen = screenWorkspaces
	a.filterMode = false
	a.filterText = ""
	return a, nil
}

func (a *App) handleHomeNavKey(key string, total int) bool {
	switch key {
	case "up", "k":
		a.selectedIndex = moveIndex(a.selectedIndex, total, a.columns, "up")
		return true
	case "down", "j":
		a.selectedIndex = moveIndex(a.selectedIndex, total, a.columns, "down")
		return true
	case "left", "h":
		a.selectedIndex = moveIndex(a.selectedIndex, total, a.columns, "left")
		return true
	case "right", "l":
		a.selectedIndex = moveIndex(a.selectedIndex, total, a.columns, "right")
		return true
	}
	return false
}

func clampedSelectedRepo(visible []model.RepoStatus, selectedIndex int) (int, model.RepoStatus, bool) {
	if len(visible) == 0 {
		return 0, model.RepoStatus{}, false
	}
	idx := clamp(selectedIndex, 0, len(visible)-1)
	return idx, visible[idx], true
}

func (a *App) openSelectedRepoDetail(visible []model.RepoStatus) tea.Cmd {
	idx, repo, ok := clampedSelectedRepo(visible, a.selectedIndex)
	if !ok {
		return nil
	}
	a.selectedIndex = idx
	a.screen = screenDetail
	a.detailTab = tabPR
	a.detailPRIdx = 0
	a.detailISIdx = 0
	a.prList = nil
	a.issues = nil
	a.remoteErr = ""
	a.detailLoading = true
	return a.loadRemoteCmd(repo, false)
}

func (a *App) handleHomeGitAction(key string, visible []model.RepoStatus) tea.Cmd {
	switch key {
	case "f":
		if _, repo, ok := clampedSelectedRepo(visible, a.selectedIndex); ok {
			a.repoRefreshing[repo.Path] = true
			return a.pullCurrentCmd(repo.Path)
		}
	case "F":
		if len(a.repos) > 0 {
			paths := make([]string, len(a.repos))
			for i, repo := range a.repos {
				a.repoRefreshing[repo.Path] = true
				paths[i] = repo.Path
			}
			return a.pullAllCmd(paths)
		}
	case "g":
		if _, repo, ok := clampedSelectedRepo(visible, a.selectedIndex); ok {
			return a.runLazygitCmd(repo.Path)
		}
	}
	return nil
}

func (a *App) handleHomeActionKey(key string, visible []model.RepoStatus) (tea.Cmd, bool) {
	switch key {
	case "r":
		a.loading = true
		return a.refreshAllCmd(), true
	case "/":
		a.filterMode = true
		return nil, true
	case " ", "enter":
		return a.openSelectedRepoDetail(visible), true
	case "f", "F", "g":
		return a.handleHomeGitAction(key, visible), true
	}
	return nil, false
}

func (a *App) updateHome(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return a, tea.Quit
	}
	if key == "q" || key == "esc" {
		return a.handleHomeExitKey()
	}

	visible := a.filteredRepos()
	if a.handleHomeNavKey(key, len(visible)) {
		return a, nil
	}
	if cmd, ok := a.handleHomeActionKey(key, visible); ok {
		return a, cmd
	}
	return a, nil
}

func (a *App) handleDetailNavKey(key string) bool {
	switch key {
	case "tab", "right", "left", "shift+tab":
		a.detailTab = tab((int(a.detailTab) + 1) % 2)
		return true
	case "1":
		a.detailTab = tabPR
		return true
	case "2":
		a.detailTab = tabIssue
		return true
	case "up", "k":
		a.moveDetailSelection(-1)
		return true
	case "down", "j":
		a.moveDetailSelection(1)
		return true
	}
	return false
}

func (a *App) moveDetailSelection(delta int) {
	if a.detailTab == tabPR {
		a.detailPRIdx = clamp(a.detailPRIdx+delta, 0, max(0, len(a.prList)-1))
	} else if a.detailTab == tabIssue {
		a.detailISIdx = clamp(a.detailISIdx+delta, 0, max(0, len(a.issues)-1))
	}
}

func (a *App) handleDetailActionKey(key string, current model.RepoStatus) (tea.Cmd, bool) {
	switch key {
	case "r":
		if current.Name != "" {
			a.detailLoading = true
			return a.loadRemoteCmd(current, true), true
		}
		return nil, true
	case "o":
		return a.openCurrentURLCmd(), true
	case "d":
		if a.detailTab == tabPR && len(a.prList) > 0 {
			a.screen = screenDiff
			a.diffSourceScreen = screenDetail
			a.diffLoading = true
			a.diffSeq++
			a.diffViewport = viewport.New(20, 5)
			a.syncDiffViewportSize()
			return a.loadPRDiffCmd(current, a.prList[a.detailPRIdx].Number, a.diffSeq), true
		}
		return nil, true
	}
	return nil, false
}

func (a *App) updateDetail(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "q" || key == "backspace" {
		a.screen = screenHome
		return a, nil
	}
	if a.handleDetailNavKey(key) {
		return a, nil
	}
	if cmd, ok := a.handleDetailActionKey(key, a.currentRepo()); ok {
		return a, cmd
	}
	return a, nil
}

func (a *App) handleDiffGlobalKey(key string, isSimpleMode bool) bool {
	switch key {
	case "q":
		a.screen = a.diffSourceScreen
		return true
	case "tab":
		if !isSimpleMode {
			a.diffFocusLeft = !a.diffFocusLeft
		}
		return true
	case "right":
		a.diffFocusLeft = false
		return true
	case "left":
		a.diffFocusLeft = true
		return true
	case "ctrl+u":
		a.diffViewport.LineUp(1)
		return true
	case "ctrl+d":
		a.diffViewport.LineDown(1)
		return true
	}
	return false
}

func (a *App) handleDiffLeftPanelKey(key string) {
	if a.diffTree == nil {
		return
	}
	fileCount := len(a.diffTree.FileList)
	switch key {
	case "up", "k":
		if a.diffFileIdx > 0 {
			a.diffFileIdx--
			a.updateDiffContent()
			a.syncDiffLeftOffset()
		}
	case "down", "j":
		if a.diffFileIdx < fileCount-1 {
			a.diffFileIdx++
			a.updateDiffContent()
			a.syncDiffLeftOffset()
		}
	}
}

func (a *App) updateDiff(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	isSimpleMode := a.isDiffSimpleMode()

	if a.handleDiffGlobalKey(key, isSimpleMode) {
		return a, nil
	}

	if isSimpleMode || !a.diffFocusLeft {
		var cmd tea.Cmd
		a.diffViewport, cmd = a.diffViewport.Update(msg)
		return a, cmd
	}

	a.handleDiffLeftPanelKey(key)
	return a, nil
}

// updateDiffContent updates the right panel with the selected file's diff
func (a *App) updateDiffContent() {
	if a.diffTree == nil || len(a.diffTree.Files) == 0 {
		return
	}

	file := a.diffTree.GetFileByIndex(a.diffFileIdx)
	if file != nil {
		content := file.Content
		if content == "" {
			content = "Diff 内容由于 PR 过大无法直接通过 API 获取，请在浏览器中查看。"
		}
		a.diffViewport.SetContent(colorizeDiff(content))
	} else {
		a.diffViewport.SetContent(colorizeDiff(a.diffContent))
	}
	a.diffViewport.GotoTop()
}

func (a *App) View() string {
	if a.width == 0 || a.height == 0 {
		return "初始化中..."
	}
	switch a.screen {
	case screenWorkspaces:
		return a.viewWorkspaces()
	case screenHome:
		return a.viewHome()
	case screenDetail:
		return a.viewDetail()
	case screenDiff:
		return a.viewDiff()
	default:
		return ""
	}
}

func (a *App) buildStartTabsHeader() (string, string) {
	header := titleStyle.Render("Repo Monitor - Workspaces")
	tabLabels := []string{"workspace", "pr", "issues"}
	tabStrs := make([]string, len(tabLabels))
	for i, label := range tabLabels {
		if startTab(i) == a.startTab {
			tabStrs[i] = tabActiveStyle.Render("[" + label + "]")
		} else {
			tabStrs[i] = tabInactiveStyle.Render(" " + label + " ")
		}
	}
	return header, strings.Join(tabStrs, "  ")
}

func (a *App) buildStartHelpText() string {
	if a.startTab == startTabWorkspace {
		return HelpKeyStyle.Render("Tab/←→") + HelpDescStyle.Render(" 切换页签  ") +
			HelpKeyStyle.Render("1/2/3") + HelpDescStyle.Render(" 快速切换  ") +
			HelpKeyStyle.Render("↑↓") + HelpDescStyle.Render(" 选择  ") +
			HelpKeyStyle.Render("Enter") + HelpDescStyle.Render(" 进入  ") +
			HelpKeyStyle.Render("q") + HelpDescStyle.Render(" 退出")
	}

	helpText := HelpKeyStyle.Render("Tab/←→") + HelpDescStyle.Render(" 切换页签  ") +
		HelpKeyStyle.Render("1/2/3") + HelpDescStyle.Render(" 快速切换  ") +
		HelpKeyStyle.Render("↑↓") + HelpDescStyle.Render(" 选择  ") +
		HelpKeyStyle.Render("r") + HelpDescStyle.Render(" 刷新  ")
	if a.startTab == startTabPR {
		helpText += HelpKeyStyle.Render("d") + HelpDescStyle.Render(" diff  ")
	}
	return helpText + HelpKeyStyle.Render("o") + HelpDescStyle.Render(" 打开链接  ") +
		HelpKeyStyle.Render("q") + HelpDescStyle.Render(" 退出")
}

func (a *App) buildWorkspaceCardsRows(columns int) []string {
	rows := make([]string, 0)
	index := 0
	for group := range slices.Chunk(a.workspaces, columns) {
		cards := make([]string, 0, len(group))
		for _, repo := range group {
			cards = append(cards, a.renderWorkspaceCard(repo, index == a.selectedWsIndex))
			index++
		}
		if len(cards) == 1 {
			rows = append(rows, cards[0])
			continue
		}
		segments := make([]string, 0)
		for idx, card := range cards {
			if idx != 0 {
				segments = append(segments, strings.Repeat(" ", cardGap))
			}
			segments = append(segments, card)
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, segments...))
	}
	return rows
}

type cardWindow struct {
	height      int
	selectedRow int
}

func visibleCardRows(rows []string, window cardWindow) []string {
	if len(rows) == 0 {
		return []string{}
	}
	rowHeight := max(1, lipgloss.Height(rows[0]))
	displayRows := max(0, window.height/rowHeight)
	if displayRows == 0 {
		return []string{}
	}
	startRow, endRow := calculateScrollWindow(len(rows), window.selectedRow, displayRows)
	return rows[startRow:endRow]
}

func (a *App) viewWorkspaces() string {
	header, tabLine := a.buildStartTabsHeader()
	help := a.buildStartHelpText()
	headerLines := []string{header, tabLine, ""}

	if a.startTab == startTabPR {
		return composeWithFooter(a.height, a.renderStartPRLines(headerLines), help)
	}
	if a.startTab == startTabIssue {
		return composeWithFooter(a.height, a.renderStartIssueLines(headerLines), help)
	}
	if len(a.workspaces) == 0 {
		bodyLines := append(headerLines, "无工作区配置，请编辑 ~/.config/peekgit/config.json")
		return composeWithFooter(a.height, bodyLines, help)
	}

	columns := max(1, a.columns)
	rows := a.buildWorkspaceCardsRows(columns)
	visibleRows := visibleCardRows(rows, cardWindow{height: a.height - len(headerLines) - 2, selectedRow: a.selectedWsIndex / columns})

	bodyLines := append(headerLines, visibleRows...)
	bodyLines = append(bodyLines, "")
	return composeWithFooter(a.height, bodyLines, help)
}

func (a *App) renderWorkspaceCard(name string, selected bool) string {
	s := getBorderStyle(selected).Width(a.cardWidth)

	nameStr := CardHeaderStyle.Render(name)
	countStr := labelDimStyle.Render(fmt.Sprintf("%d repos", a.workspaceCounts[name]))

	var indicator string
	if a.workspaceChecking[name] {
		indicator = " " + a.spinner.View()
	} else if a.workspaceHasUpdate[name] {
		indicator = " " + dirtyStyle.Render("↓")
	}

	return s.Render(nameStr + indicator + "\n" + countStr)
}

func (a *App) renderStartPRLines(headerLines []string) []string {
	if !a.gh.Authenticated() {
		lines := append([]string{}, headerLines...)
		lines = a.appendStartRefreshHint(lines)
		return append(lines, "当前未登录 GitHub，无法显示 PR 列表")
	}
	lines := append([]string{}, headerLines...)
	lines = a.appendStartRefreshHint(lines)
	if a.startPRErr != "" {
		return append(lines, ErrorBannerStyle.Render("⚠ "+a.startPRErr))
	}
	if len(a.startPRs) == 0 {
		if a.startLoading {
			return append(lines, a.spinner.View()+" 加载当前账号 PR 中...")
		}
		return append(lines, "当前账号下暂无 PR")
	}

	return a.buildStartPRTableLines(lines)
}

func (a *App) buildStartPRTableLines(lines []string) []string {
	listHeight := max(0, a.height-len(lines)-1)
	idWidth := maxPRNumberWidthAccount(a.startPRs)
	listLines := append([]string{}, lines...)
	listLines = append(listLines, renderTableHeaderLine(prTableHeader(a.width, idWidth)))
	itemHeight := max(0, listHeight-1)
	start, end := calculateScrollWindow(len(a.startPRs), a.startPRIdx, itemHeight)
	for i := start; i < end; i++ {
		pr := a.startPRs[i]
		line := prTableRow(
			a.width,
			idWidth,
			pr.Number,
			"["+pr.RepoFull+"] "+pr.Title,
			prStartLabelSummary(pr.StateLabel, pr.CIStatus),
			pr.UpdatedAt,
		)
		listLines = append(listLines, renderSelectableLine(line, i == a.startPRIdx))
	}
	return listLines
}

func (a *App) renderStartIssueLines(headerLines []string) []string {
	if !a.gh.Authenticated() {
		lines := append([]string{}, headerLines...)
		lines = a.appendStartRefreshHint(lines)
		return append(lines, "当前未登录 GitHub，无法显示 Issues 列表")
	}
	lines := append([]string{}, headerLines...)
	lines = a.appendStartRefreshHint(lines)
	if a.startIssueErr != "" {
		return append(lines, ErrorBannerStyle.Render("⚠ "+a.startIssueErr))
	}
	if len(a.startIssues) == 0 {
		if a.startLoading {
			return append(lines, a.spinner.View()+" 加载当前账号 Issues 中...")
		}
		return append(lines, "当前账号下暂无 Issues（我创建或指派给我）")
	}

	return a.buildStartIssueTableLines(lines)
}

func (a *App) buildStartIssueTableLines(lines []string) []string {
	listHeight := max(0, a.height-len(lines)-1)
	idWidth := maxIssueNumberWidthAccount(a.startIssues)
	listLines := append([]string{}, lines...)
	listLines = append(listLines, renderTableHeaderLine(issueTableHeader(a.width, idWidth)))
	itemHeight := max(0, listHeight-1)
	start, end := calculateScrollWindow(len(a.startIssues), a.startIssueIdx, itemHeight)
	for i := start; i < end; i++ {
		is := a.startIssues[i]
		labelText := "-"
		if len(is.Labels) > 0 {
			labelText = strings.Join(is.Labels, ", ")
		}
		line := issueTableRow(a.width, idWidth, is.Number, "["+is.RepoFull+"] "+is.Title, []string{labelText}, is.UpdatedAt)
		listLines = append(listLines, renderSelectableLine(line, i == a.startIssueIdx))
	}
	return listLines
}

func (a *App) appendStartRefreshHint(lines []string) []string {
	if a.startLoading {
		return append(lines, a.spinner.View()+" 刷新中...")
	}
	if currentTime().Before(a.startRefreshNoticeUntil) {
		return append(lines, loadingStyle.Render("已触发刷新"))
	}
	return lines
}

func (a *App) shouldLoadAccountRemote(tab startTab) bool {
	if tab != startTabPR && tab != startTabIssue {
		return false
	}
	return a.gh.Authenticated() && len(a.startPRs) == 0 && len(a.startIssues) == 0 && !a.startLoading
}

func (a *App) switchStartTab(next startTab) tea.Cmd {
	if next < startTabWorkspace {
		next = startTabIssue
	}
	if next > startTabIssue {
		next = startTabWorkspace
	}
	a.startTab = next
	if a.shouldLoadAccountRemote(next) {
		a.startLoading = true
		return a.loadAccountRemoteCmd()
	}
	return nil
}

func (a *App) loadAccountRemoteCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		prs, errPR := a.gh.ListMyPullRequests(ctx)
		issues, errIssue := a.gh.ListMyIssues(ctx)
		prErrText := ""
		issueErrText := ""
		if errPR == ghprovider.ErrUnauthenticated || errIssue == ghprovider.ErrUnauthenticated {
			prErrText = "unauth"
			issueErrText = "unauth"
			prs = []model.AccountPullRequestItem{}
			issues = []model.AccountIssueItem{}
		} else {
			if errPR != nil {
				prErrText = errPR.Error()
			}
			if errIssue != nil {
				issueErrText = errIssue.Error()
			}
		}
		return accountRemoteLoadedMsg{prs: prs, items: issues, prErr: prErrText, issueErr: issueErrText}
	}
}

func (a *App) openWorkspaceTabCurrentURLCmd() tea.Cmd {
	url := ""
	if a.startTab == startTabPR && len(a.startPRs) > 0 {
		url = a.startPRs[a.startPRIdx].HTMLURL
	}
	if a.startTab == startTabIssue && len(a.startIssues) > 0 {
		url = a.startIssues[a.startIssueIdx].HTMLURL
	}
	return openURLCmd(url)
}

func (a *App) buildHomeHeaderLines() []string {
	wsName := ""
	if 0 <= a.selectedWsIndex && a.selectedWsIndex < len(a.workspaces) {
		wsName = a.workspaces[a.selectedWsIndex]
	}
	header := titleStyle.Render("Repo Monitor")
	if wsName != "" {
		header += "  " + wsPathStyle.Render(fmt.Sprintf("[%s]", wsName))
	}
	tokenState := tokenBadStyle.Render("token: unauth")
	if a.gh.Authenticated() {
		tokenState = tokenOKStyle.Render("token: github ✓")
	}
	lines := []string{header, tokenState}
	if a.errText != "" {
		lines = append(lines, ErrorBannerStyle.Render("⚠ "+a.errText))
	}
	if a.loading {
		lines = append(lines, a.spinner.View()+" 刷新中...")
	}
	return lines
}

func (a *App) buildHomeHelpText() string {
	if a.filterMode {
		return searchInfoStyle.Render("过滤中: ") + a.filterText +
			HelpDescStyle.Render("  (") + HelpKeyStyle.Render("Enter/ESC") + HelpDescStyle.Render(" 结束)")
	}
	return HelpKeyStyle.Render("↑↓←→/hjkl") + HelpDescStyle.Render(" 选择  ") +
		HelpKeyStyle.Render("Space") + HelpDescStyle.Render(" 进入  ") +
		HelpKeyStyle.Render("/") + HelpDescStyle.Render(" 过滤  ") +
		HelpKeyStyle.Render("r") + HelpDescStyle.Render(" 刷新  ") +
		HelpKeyStyle.Render("f") + HelpDescStyle.Render(" pull  ") +
		HelpKeyStyle.Render("F") + HelpDescStyle.Render(" pull全部  ") +
		HelpKeyStyle.Render("g") + HelpDescStyle.Render(" lazygit  ") +
		HelpKeyStyle.Render("q/ESC") + HelpDescStyle.Render(" 返回")
}

func (a *App) buildRepoCardsRows(repos []model.RepoStatus, columns int, selectedIdx int) []string {
	rows := make([]string, 0)
	index := 0
	for group := range slices.Chunk(repos, columns) {
		cards := make([]string, 0, len(group))
		for _, repo := range group {
			cards = append(cards, a.renderCard(repo, index == selectedIdx))
			index++
		}
		if len(cards) == 1 {
			rows = append(rows, cards[0])
			continue
		}
		segments := make([]string, 0)
		for idx, card := range cards {
			if idx != 0 {
				segments = append(segments, strings.Repeat(" ", cardGap))
			}
			segments = append(segments, card)
		}
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, segments...))
	}
	return rows
}

func (a *App) viewHome() string {
	columns := max(1, a.columns)
	help := a.buildHomeHelpText()
	headerLines := a.buildHomeHeaderLines()
	repos := a.filteredRepos()

	if a.loading && len(repos) == 0 {
		bodyLines := append(headerLines, a.spinner.View()+" 刷新中...", "")
		return composeWithFooter(a.height, bodyLines, help)
	}
	if len(repos) == 0 {
		bodyLines := append(headerLines, "没有仓库（可调整过滤条件）")
		return composeWithFooter(a.height, bodyLines, help)
	}

	selectedIdx := clamp(a.selectedIndex, 0, len(repos)-1)
	rows := a.buildRepoCardsRows(repos, columns, selectedIdx)
	visibleRows := visibleCardRows(rows, cardWindow{height: a.height - len(headerLines) - 2, selectedRow: selectedIdx / columns})
	bodyLines := append(headerLines, visibleRows...)
	return composeWithFooter(a.height, bodyLines, help)
}

func (a *App) renderCard(repo model.RepoStatus, selected bool) string {
	s := getBorderStyle(selected).Width(a.cardWidth)

	nameStr := CardHeaderStyle.Render(repo.Name)
	dirtyStr := ""
	if repo.Dirty {
		dirtyStr = TagDirtyStyle.Render(" ✎")
	}

	pr := "-"
	if repo.PROpen != nil {
		pr = fmt.Sprintf("%d", *repo.PROpen)
	}
	issue := "-"
	if repo.IssueOpen != nil {
		issue = fmt.Sprintf("%d", *repo.IssueOpen)
	}
	errMark := ""
	if repo.Error != "" {
		errMark = errStyle.Render(" !" + string(repo.Error))
	}

	line1 := nameStr + dirtyStr
	if a.repoRefreshing[repo.Path] {
		line1 += " " + a.spinner.View()
	}
	line2 := labelDimStyle.Render("branch: ") + repo.Branch + "  " + renderSyncColored(repo.Sync, repo.Ahead, repo.Behind)
	line3 := TagStyle.Render("PR ") + pr + "  " +
		TagStyle.Render("Issues ") + issue + errMark

	return s.Render(line1 + "\n" + line2 + "\n" + line3)
}

func (a *App) buildDetailHeaderLines(repo model.RepoStatus) []string {
	header := titleStyle.Render(repo.Name)
	if a.detailLoading {
		header += "  " + a.spinner.View() + " 刷新中..."
	}
	header += " " +
		labelDimStyle.Render("(branch: ") + repo.Branch +
		labelDimStyle.Render("  status: ") + renderSyncColored(repo.Sync, repo.Ahead, repo.Behind) +
		labelDimStyle.Render(")")

	tabLabels := []string{"PRs", "Issues"}
	tabStrs := make([]string, len(tabLabels))
	for i, label := range tabLabels {
		if tab(i) == a.detailTab {
			tabStrs[i] = tabActiveStyle.Render("[" + label + "]")
		} else {
			tabStrs[i] = tabInactiveStyle.Render(" " + label + " ")
		}
	}
	lines := []string{header, strings.Join(tabStrs, "  ")}
	if a.errText != "" {
		lines = append(lines, ErrorBannerStyle.Render("⚠ "+a.errText))
	}
	if a.remoteErr != "" {
		lines = append(lines, ErrorBannerStyle.Render("⚠ 远端: "+a.remoteErr))
	}
	return lines
}

func (a *App) buildDetailHelpText() string {
	refreshHint := HelpKeyStyle.Render("r") + HelpDescStyle.Render(" 刷新  ")
	if a.detailTab == tabPR {
		return HelpKeyStyle.Render("↑↓") + HelpDescStyle.Render(" 选择  ") +
			HelpKeyStyle.Render("d") + HelpDescStyle.Render(" diff  ") +
			HelpKeyStyle.Render("o") + HelpDescStyle.Render(" 打开  ") +
			refreshHint +
			HelpKeyStyle.Render("q") + HelpDescStyle.Render(" 返回")
	}
	return HelpKeyStyle.Render("↑↓") + HelpDescStyle.Render(" 选择  ") +
		HelpKeyStyle.Render("o") + HelpDescStyle.Render(" 打开  ") +
		refreshHint +
		HelpKeyStyle.Render("q") + HelpDescStyle.Render(" 返回")
}

func (a *App) buildDetailPRListLines(listHeight int) []string {
	if len(a.prList) == 0 {
		if a.detailLoading {
			return []string{a.spinner.View() + " 加载中..."}
		}
		return []string{"暂无 PR"}
	}
	idWidth := maxPRNumberWidthDetail(a.prList)
	listLines := []string{renderTableHeaderLine(prTableHeader(a.width, idWidth))}
	itemHeight := max(0, listHeight-1)
	start, end := calculateScrollWindow(len(a.prList), a.detailPRIdx, itemHeight)
	for i := start; i < end; i++ {
		pr := a.prList[i]
		line := prTableRow(
			a.width,
			idWidth,
			pr.Number,
			pr.Title+" ["+emptyDash(pr.HeadBranch)+" -> "+emptyDash(pr.BaseBranch)+"]",
			emptyDash(pr.Author),
			pr.UpdatedAt,
		)
		listLines = append(listLines, renderSelectableLine(line, i == a.detailPRIdx))
	}
	return listLines
}

func (a *App) buildDetailIssueListLines(listHeight int) []string {
	if len(a.issues) == 0 {
		if a.detailLoading {
			return []string{a.spinner.View() + " 加载中..."}
		}
		return []string{"暂无 Issues"}
	}
	idWidth := maxIssueNumberWidthDetail(a.issues)
	listLines := []string{renderTableHeaderLine(issueTableHeader(a.width, idWidth))}
	itemHeight := max(0, listHeight-1)
	start, end := calculateScrollWindow(len(a.issues), a.detailISIdx, itemHeight)
	for i := start; i < end; i++ {
		is := a.issues[i]
		line := issueTableRow(a.width, idWidth, is.Number, is.Title, is.Labels, is.UpdatedAt)
		listLines = append(listLines, renderSelectableLine(line, i == a.detailISIdx))
	}
	return listLines
}

func (a *App) viewDetail() string {
	repo := a.currentRepo()
	headerLines := a.buildDetailHeaderLines(repo)
	subHelp := a.buildDetailHelpText()
	listHeight := max(0, a.height-len(headerLines)-1)

	var listLines []string
	if a.detailTab == tabPR {
		listLines = a.buildDetailPRListLines(listHeight)
	} else {
		listLines = a.buildDetailIssueListLines(listHeight)
	}

	res := append(headerLines, listLines...)
	return composeWithFooter(a.height, res, subHelp)
}

func calculateScrollWindow(itemCount, selectedIdx, height int) (int, int) {
	height = min(itemCount, height)
	start := clamp(selectedIdx-height/2, 0, itemCount-height)
	return start, start + height
}

func (a *App) calculateDiffPanelDimensions() (int, int, int) {
	leftWidth := max(25, a.width*3/10)
	rightWidth := a.width - leftWidth - 4
	rightWidth = max(40, rightWidth)
	leftWidth = max(25, a.width-rightWidth-4)
	contentHeight := max(3, a.height-4)
	return leftWidth, rightWidth, contentHeight
}

func (a *App) currentDiffFilePath() string {
	if a.diffTree == nil {
		return ""
	}
	if file := a.diffTree.GetFileByIndex(a.diffFileIdx); file != nil {
		return file.Path
	}
	return ""
}

func (a *App) renderDiffRightPanel(rightWidth, contentHeight int, currentFile string) string {
	rightTitle := " Diff "
	if currentFile != "" {
		displayName := truncateLeftWithEllipsis(currentFile, max(1, rightWidth-10))
		rightTitle = diffMetaStyle.Render(" " + displayName + " ")
	}
	return getBorderStyle(!a.diffFocusLeft).
		Width(rightWidth).
		Height(contentHeight).
		Render(rightTitle + "\n" + a.diffViewport.View())
}

func (a *App) renderDiffLeftPanel(leftWidth, contentHeight int) string {
	leftTitle := dirStyle.Render(" Files ")
	leftContent := a.renderFileTree(leftWidth-4, contentHeight-1)
	return getBorderStyle(a.diffFocusLeft).
		Width(leftWidth).
		Height(contentHeight).
		Render(leftTitle + "\n" + leftContent)
}

func (a *App) buildDiffHelpText(fileCount int) string {
	panelHint := HelpDescStyle.Render("[")
	if a.diffFocusLeft {
		panelHint += HelpKeyStyle.Render("Files")
	} else {
		panelHint += HelpKeyStyle.Render("Diff")
	}
	panelHint += HelpDescStyle.Render("]")
	return panelHint + HelpDescStyle.Render("  ") +
		HelpKeyStyle.Render("↑↓") + HelpDescStyle.Render("选择  ") +
		HelpKeyStyle.Render("←→") + HelpDescStyle.Render("切换面板  ") +
		HelpKeyStyle.Render("ctrl+u/d") + HelpDescStyle.Render("逐行滚动  ") +
		HelpDescStyle.Render("[") + HelpKeyStyle.Render("q") + HelpDescStyle.Render("]退出  ") +
		cursorStyle.Render("●") + HelpDescStyle.Render(fmt.Sprintf(" %d files", fileCount))
}

func (a *App) isDiffSimpleMode() bool {
	return a.height < 10 || a.width < 69
}

func (a *App) syncDiffViewportSize() {
	if a.isDiffSimpleMode() {
		a.diffViewport.Width = max(20, a.width-2)
		a.diffViewport.Height = max(0, a.height-2)
		return
	}
	_, rightWidth, contentHeight := a.calculateDiffPanelDimensions()
	a.diffViewport.Width = max(20, rightWidth-2)
	a.diffViewport.Height = max(1, contentHeight-1)
}

func (a *App) syncDiffLeftOffset() {
	if a.isDiffSimpleMode() || !a.hasDiffTreeFiles() {
		a.diffLeftOffset = 0
		return
	}
	_, _, contentHeight := a.calculateDiffPanelDimensions()
	treeLines := a.collectDiffTreeLines()
	selectedLineIdx := findSelectedFileLine(treeLines, a.diffFileIdx)
	a.diffLeftOffset = calculateFileTreeOffset(a.diffLeftOffset, len(treeLines), max(1, contentHeight-1), selectedLineIdx)
}

func (a *App) viewDiff() string {
	if a.diffLoading {
		return a.spinner.View() + " 加载 diff 中..."
	}
	if a.height <= 1 {
		return HelpKeyStyle.Render("[q]") + HelpDescStyle.Render(" 返回")
	}
	if a.isDiffSimpleMode() {
		return a.viewDiffSimple()
	}

	leftWidth, rightWidth, contentHeight := a.calculateDiffPanelDimensions()
	currentFile := a.currentDiffFilePath()
	leftPanel := a.renderDiffLeftPanel(leftWidth, contentHeight)
	rightPanel := a.renderDiffRightPanel(rightWidth, contentHeight, currentFile)
	panels := lipgloss.JoinHorizontal(lipgloss.Top, leftPanel, rightPanel)

	fileCount := 0
	if a.diffTree != nil {
		fileCount = len(a.diffTree.Files)
	}
	help := a.buildDiffHelpText(fileCount)
	return strings.Join([]string{"", panels, help}, "\n")
}

func maxIssueNumberWidthAccount(items []model.AccountIssueItem) int {
	maxW := lipgloss.Width("ID")
	for _, it := range items {
		w := lipgloss.Width(fmt.Sprintf("#%d", it.Number))
		maxW = max(maxW, w)
	}
	return max(4, maxW)
}

func maxIssueNumberWidthDetail(items []model.IssueItem) int {
	maxW := lipgloss.Width("ID")
	for _, it := range items {
		w := lipgloss.Width(fmt.Sprintf("#%d", it.Number))
		maxW = max(maxW, w)
	}
	return max(4, maxW)
}

func maxPRNumberWidthAccount(items []model.AccountPullRequestItem) int {
	maxW := lipgloss.Width("ID")
	for _, it := range items {
		w := lipgloss.Width(fmt.Sprintf("#%d", it.Number))
		maxW = max(maxW, w)
	}
	return max(4, maxW)
}

func maxPRNumberWidthDetail(items []model.PullRequestItem) int {
	maxW := lipgloss.Width("ID")
	for _, it := range items {
		w := lipgloss.Width(fmt.Sprintf("#%d", it.Number))
		maxW = max(maxW, w)
	}
	return max(4, maxW)
}

func issueTableHeader(totalWidth int, idWidth int) string {
	titleW, labelsW, updatedW := issueTableColumnWidths(totalWidth, idWidth)
	return formatIssueTableRow(idWidth, titleW, labelsW, updatedW, "ID", "TITLE", "LABELS", "UPDATED")
}

func prTableHeader(totalWidth int, idWidth int) string {
	titleW, labelsW, updatedW := issueTableColumnWidths(totalWidth, idWidth)
	return formatIssueTableRow(idWidth, titleW, labelsW, updatedW, "ID", "TITLE", "LABELS", "UPDATED")
}

func issueTableRow(totalWidth int, idWidth int, number int, title string, labels []string, updatedAt time.Time) string {
	titleW, labelsW, updatedW := issueTableColumnWidths(totalWidth, idWidth)
	labelText := "-"
	if len(labels) > 0 {
		labelText = strings.Join(labels, ", ")
	}
	return formatIssueTableRow(
		idWidth,
		titleW,
		labelsW,
		updatedW,
		fmt.Sprintf("#%d", number),
		title,
		labelText,
		formatRelativeTime(updatedAt, currentTime()),
	)
}

func prTableRow(totalWidth int, idWidth int, number int, title string, labels string, updatedAt time.Time) string {
	titleW, labelsW, updatedW := issueTableColumnWidths(totalWidth, idWidth)
	return formatIssueTableRow(
		idWidth,
		titleW,
		labelsW,
		updatedW,
		fmt.Sprintf("#%d", number),
		title,
		labels,
		formatRelativeTime(updatedAt, currentTime()),
	)
}

func prStartLabelSummary(stateLabel string, ciStatus string) string {
	state := strings.TrimSpace(stateLabel)
	if state == "" {
		state = "OPEN"
	}
	ci := strings.TrimSpace(ciStatus)
	if ci == "" {
		ci = "UNKNOWN"
	}
	return state + ", CI:" + ci
}

func renderSelectableLine(line string, selected bool) string {
	base := "  " + line
	if selected {
		return getSelectionStyle(true).Render(base)
	}
	return base
}

func renderTableHeaderLine(line string) string {
	return labelDimStyle.Render("  " + line)
}

func issueTableColumnWidths(totalWidth int, idWidth int) (titleWidth int, labelsWidth int, updatedWidth int) {
	totalWidth = max(40, totalWidth)
	labelsWidth = 12
	updatedWidth = 20
	gapTotal := 6
	titleWidth = totalWidth - idWidth - labelsWidth - updatedWidth - gapTotal

	minTitle := 20
	minLabels := 8
	minUpdated := 16

	deficit := max(0, minTitle-titleWidth)
	shift := min(deficit, labelsWidth-minLabels)
	labelsWidth -= shift
	deficit -= shift
	shift = min(deficit, updatedWidth-minUpdated)
	updatedWidth -= shift
	titleWidth = totalWidth - idWidth - labelsWidth - updatedWidth - gapTotal

	titleWidth = max(10, titleWidth)

	return titleWidth, labelsWidth, updatedWidth
}

func formatIssueTableRow(idWidth int, titleWidth int, labelsWidth int, updatedWidth int, id string, title string, labels string, updated string) string {
	return formatIssueCell(id, idWidth) + "  " +
		formatIssueCell(title, titleWidth) + "  " +
		formatIssueCell(labels, labelsWidth) + "  " +
		formatIssueCell(updated, updatedWidth)
}

func formatIssueCell(s string, width int) string {
	truncated := truncateWithEllipsis(strings.TrimSpace(s), width)
	pad := width - lipgloss.Width(truncated)
	return truncated + strings.Repeat(" ", max(0, pad))
}

func truncateWithEllipsis(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	runes := []rune(s)
	out := ""
	for _, r := range runes {
		next := out + string(r)
		if lipgloss.Width(next) > maxWidth-1 {
			break
		}
		out = next
	}
	return out + "…"
}

func formatPlural(val int, unit string) string {
	if val <= 1 {
		return "about 1 " + unit + " ago"
	}
	return fmt.Sprintf("about %d %ss ago", val, unit)
}

func formatRelativeTime(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t).Abs()
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return formatPlural(int(d/time.Minute), "minute")
	}
	if d < 24*time.Hour {
		return formatPlural(int(d/time.Hour), "hour")
	}
	if d < 30*24*time.Hour {
		return formatPlural(int(d/(24*time.Hour)), "day")
	}
	if d < 365*24*time.Hour {
		return formatPlural(int(d/(30*24*time.Hour)), "month")
	}
	return formatPlural(int(d/(365*24*time.Hour)), "year")
}

// viewDiffSimple renders a simple single-panel diff view for small screens
func (a *App) viewDiffSimple() string {
	header := diffHeaderStyle.Render("Diff")
	help := HelpKeyStyle.Render("ctrl+u/d") + HelpDescStyle.Render(" 滚动  ") + HelpKeyStyle.Render("[q]") + HelpDescStyle.Render(" 返回")

	headerLines := []string{header}
	bodyLines := append(headerLines, strings.Split(a.diffViewport.View(), "\n")...)
	return composeWithFooter(a.height, bodyLines, help)
}

func (a *App) collectDiffTreeLines() []treeLine {
	var treeLines []treeLine
	fileCounter := 0
	a.buildTreeLines(a.diffTree.Tree, 0, &treeLines, &fileCounter)
	return treeLines
}

// renderFileTree renders the file tree for the left panel with tree structure
func (a *App) hasDiffTreeFiles() bool {
	return a.diffTree != nil && a.diffTree.Tree != nil && len(a.diffTree.Files) > 0
}

func findSelectedFileLine(treeLines []treeLine, diffFileIdx int) int {
	for i, tl := range treeLines {
		if !tl.isDir && tl.fileIndex == diffFileIdx {
			return i
		}
	}
	return 0
}

func (a *App) renderVisibleTreeLines(treeLines []treeLine, offset, height, width int) string {
	end := min(offset+height, len(treeLines))
	lines := make([]string, max(0, height))
	for i := range lines {
		lines[i] = strings.Repeat(" ", width)
	}
	for i := offset; i < end; i++ {
		lines[i-offset] = a.renderTreeLine(treeLines[i], width)
	}
	return strings.Join(lines, "\n")
}

// renderFileTree renders the file tree for the left panel with tree structure
func (a *App) renderFileTree(width, height int) string {
	if !a.hasDiffTreeFiles() {
		return labelDimStyle.Render(" 无文件变更")
	}

	treeLines := a.collectDiffTreeLines()
	offset := clamp(a.diffLeftOffset, 0, max(0, len(treeLines)-height))
	return a.renderVisibleTreeLines(treeLines, offset, height, width)
}

func calculateFileTreeOffset(currentOffset, totalLines, height, selectedLineIdx int) int {
	threshold := max(1, height/3)

	offset := currentOffset
	if selectedLineIdx < offset+threshold {
		offset = selectedLineIdx - threshold
	} else if selectedLineIdx >= offset+height-threshold {
		offset = selectedLineIdx - height + threshold + 1
	}

	return clamp(offset, 0, max(0, totalLines-height))
}

// treeLine represents a line in the file tree
type treeLine struct {
	indent    int
	name      string
	isDir     bool
	file      *FileDiff
	fileIndex int // -1 for directories
}

// buildTreeLines recursively builds flat list of tree lines
func (a *App) buildTreeLines(node *DiffNode, indent int, lines *[]treeLine, fileCounter *int) {
	if node == nil {
		return
	}

	if node.IsDir {
		nextIndent := indent
		if node.Name != "" {
			*lines = append(*lines, treeLine{
				indent: indent,
				name:   node.Name,
				isDir:  true,
			})
			nextIndent = indent + 1
		}
		for _, child := range node.Children {
			a.buildTreeLines(child, nextIndent, lines, fileCounter)
		}
	} else if node.File != nil {
		idx := *fileCounter
		*lines = append(*lines, treeLine{
			indent:    indent,
			name:      node.Name,
			isDir:     false,
			file:      node.File,
			fileIndex: idx,
		})
		*fileCounter++
	}
}

// renderTreeLine renders a single tree line
func (a *App) renderTreeLine(tl treeLine, width int) string {
	if tl.isDir {
		return renderDirTreeLine(strings.Repeat("  ", tl.indent), tl.name, width)
	}
	return renderFileDiffTreeLine(tl, width, tl.fileIndex == a.diffFileIdx, a.diffFocusLeft)
}

func renderDirTreeLine(indentStr, name string, width int) string {
	prefix := indentStr + "📂 "
	avail := width - lipgloss.Width(prefix) - lipgloss.Width("/")
	if avail <= 0 {
		return TreeDirStyle.Render(prefix + name + "/")
	}
	return TreeDirStyle.Render(prefix + truncateWithEllipsis(name, avail) + "/")
}

func renderFileDiffTreeLine(tl treeLine, width int, isSelected, focusLeft bool) string {
	indentStr := strings.Repeat("  ", tl.indent)
	statusIcon := getFileStatusIcon(tl.file)
	statsStr := getFileStatsStr(tl.file)

	prefixWidth := lipgloss.Width(indentStr) + 3
	avail := width - prefixWidth - lipgloss.Width(statsStr)
	name := tl.name
	if avail > 3 {
		name = truncateWithEllipsis(name, avail)
	}

	line := indentStr + " " + statusIcon + " " + name
	if statsStr != "" {
		line += labelDimStyle.Render(statsStr)
	}

	if isSelected {
		line = getSelectionStyle(focusLeft).Render(line)
	}

	return line
}

func getFileStatusIcon(f *FileDiff) string {
	if f == nil {
		return FileStatusModStyle.Render("~")
	}
	switch {
	case f.IsNew:
		return FileStatusNewStyle.Render("+")
	case f.IsDelete:
		return FileStatusDelStyle.Render("-")
	default:
		return FileStatusModStyle.Render("~")
	}
}

func getFileStatsStr(f *FileDiff) string {
	if f != nil && (f.AddLines > 0 || f.DelLines > 0) {
		return fmt.Sprintf(" (+%d/-%d)", f.AddLines, f.DelLines)
	}
	return ""
}

func composeWithFooter(height int, bodyLines []string, footer string) string {
	if height <= 0 {
		return ""
	}

	styledFooter := HelpBarStyle.Render(footer)

	if height == 1 {
		return styledFooter
	}

	maxBodyLines := height - 1

	flattened := make([]string, 0, len(bodyLines))
	for _, line := range bodyLines {
		flattened = append(flattened, strings.Split(line, "\n")...)
	}
	lines := make([]string, maxBodyLines)
	copy(lines, flattened)
	lines = append(lines, styledFooter)
	return strings.Join(lines, "\n")
}

func (a *App) refreshAllCmd() tea.Cmd {
	a.refreshSeq++
	seq := a.refreshSeq
	a.loading = true
	a.repoRefreshing = make(map[string]bool)
	a.repoRefreshPending = 0

	if len(a.workspaces) == 0 || a.selectedWsIndex >= len(a.workspaces) {
		a.repos = []model.RepoStatus{}
		a.reposWorkspace = ""
		a.loading = false
		return nil
	}

	wsName := a.workspaces[a.selectedWsIndex]
	if wsName != a.reposWorkspace {
		a.repos = []model.RepoStatus{}
		a.selectedIndex = 0
	}
	a.reposWorkspace = wsName
	paths := append([]string(nil), a.cfg.Global.Workspaces[wsName]...)

	return func() tea.Msg {
		repos, err := a.scanWorkspaceRepos(paths)
		if err != nil {
			return refreshDoneMsg{seq: seq, err: err}
		}
		return refreshDoneMsg{seq: seq, repos: repos}
	}
}

var scanWorkspaceReposFn = func(cfg config.Config, paths []string) ([]workspace.RepoDir, error) {
	if cfg.WorkspaceMode {
		return workspace.ScanReposWithDepth(cfg.WorkspaceRoot, cfg.WorkspaceDepth)
	}
	return workspace.ScanRepos(paths)
}

func (a *App) scanWorkspaceRepos(paths []string) ([]workspace.RepoDir, error) {
	return scanWorkspaceReposFn(a.cfg, paths)
}

func (a *App) refreshRepoCmd(seq int, name string, path string) tea.Cmd {
	return func() tea.Msg {
		a.refreshLimiter <- struct{}{}
		defer func() { <-a.refreshLimiter }()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		status := a.git.RefreshRepo(ctx, name, path)
		if a.gh.Authenticated() && status.Error != model.RepoErrNoRemote && status.Error != model.RepoErrNotARepo {
			owner, rname, err := a.git.ParseOwnerRepoFromRemote(ctx, path)
			if err == nil {
				prs, errPR := a.gh.ListPRs(ctx, owner, rname)
				issues, errIssue := a.gh.ListIssues(ctx, owner, rname)
				if errPR == nil && errIssue == nil {
					prValue := len(prs)
					issueValue := len(issues)
					status.PROpen = &prValue
					status.IssueOpen = &issueValue
				}
			}
		}

		return repoRefreshDoneMsg{seq: seq, status: status}
	}
}

func (a *App) updateRepoStatus(status model.RepoStatus) {
	for i := range a.repos {
		if a.repos[i].Path != status.Path {
			continue
		}
		a.repos[i] = status
		return
	}
}

func dedupeRepoDirsByPath(repos []workspace.RepoDir) []workspace.RepoDir {
	seen := make(map[string]struct{}, len(repos))
	out := make([]workspace.RepoDir, 0, len(repos))
	for _, repo := range repos {
		if _, ok := seen[repo.Path]; ok {
			continue
		}
		seen[repo.Path] = struct{}{}
		out = append(out, repo)
	}
	return out
}

func (a *App) loadRemoteCmd(repo model.RepoStatus, forceRefresh bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		owner, rname, err := a.git.ParseOwnerRepoFromRemote(ctx, repo.Path)
		if err != nil {
			return remoteLoadedMsg{repoPath: repo.Path, remoteErr: "no-remote"}
		}
		if forceRefresh {
			a.gh.InvalidateRepo(owner, rname)
		}
		prs, errPR := a.gh.ListPRs(ctx, owner, rname)
		issues, errIssue := a.gh.ListIssues(ctx, owner, rname)
		remoteErr := ""
		var prOpen *int
		var issueOpen *int
		if errPR == ghprovider.ErrUnauthenticated || errIssue == ghprovider.ErrUnauthenticated {
			remoteErr = "unauth"
			prs = []model.PullRequestItem{}
			issues = []model.IssueItem{}
		} else if errPR != nil || errIssue != nil {
			remoteErr = "fetch"
		} else {
			prValue := len(prs)
			issueValue := len(issues)
			prOpen = &prValue
			issueOpen = &issueValue
		}
		return remoteLoadedMsg{
			repoPath:  repo.Path,
			prs:       prs,
			issues:    issues,
			remoteErr: remoteErr,
			prOpen:    prOpen,
			issueOpen: issueOpen,
		}
	}
}

func (a *App) updateRepoOpenCounts(repoPath string, prOpen *int, issueOpen *int) {
	for i := range a.repos {
		if a.repos[i].Path != repoPath {
			continue
		}
		a.repos[i].PROpen = prOpen
		a.repos[i].IssueOpen = issueOpen
		return
	}
}

func (a *App) loadPRDiffCmd(repo model.RepoStatus, number int, seq int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		owner, rname, err := a.git.ParseOwnerRepoFromRemote(ctx, repo.Path)
		if err != nil {
			return diffLoadedMsg{seq: seq, err: err}
		}
		return a.fetchDiffOrFiles(ctx, owner, rname, number, seq)
	}
}

func (a *App) loadAccountPRDiffCmd(repoFull string, number int, seq int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		parts := strings.Split(repoFull, "/")
		if len(parts) != 2 {
			return diffLoadedMsg{seq: seq, err: fmt.Errorf("invalid repo name: %s", repoFull)}
		}
		return a.fetchDiffOrFiles(ctx, parts[0], parts[1], number, seq)
	}
}

func (a *App) fetchDiffOrFiles(ctx context.Context, owner, repo string, number int, seq int) tea.Msg {
	diff, err := a.gh.PullRequestDiff(ctx, owner, repo, number)
	if err != nil && errors.Is(err, ghprovider.ErrDiffTooLarge) {
		ghFiles, err := a.gh.ListPRFiles(ctx, owner, repo, number)
		if err != nil {
			return diffLoadedMsg{seq: seq, err: err}
		}
		files := make([]FileDiff, 0, len(ghFiles))
		for _, f := range ghFiles {
			fd := FileDiff{
				Path:     f.GetFilename(),
				Content:  f.GetPatch(),
				AddLines: f.GetAdditions(),
				DelLines: f.GetDeletions(),
			}
			switch f.GetStatus() {
			case "added":
				fd.IsNew = true
			case "removed":
				fd.IsDelete = true
			}
			files = append(files, fd)
		}
		return diffLoadedMsg{seq: seq, files: files}
	}
	if err != nil {
		return diffLoadedMsg{seq: seq, err: err}
	}
	return diffLoadedMsg{seq: seq, content: diff}
}

func openURLCmd(url string) tea.Cmd {
	if strings.TrimSpace(url) == "" {
		return nil
	}
	return func() tea.Msg {
		if err := openBrowser(url); err != nil {
			return browserErrMsg{err: err}
		}
		return nil
	}
}

func (a *App) openCurrentURLCmd() tea.Cmd {
	url := ""
	if a.detailTab == tabPR && len(a.prList) > 0 {
		url = a.prList[a.detailPRIdx].HTMLURL
	}
	if a.detailTab == tabIssue && len(a.issues) > 0 {
		url = a.issues[a.detailISIdx].HTMLURL
	}
	return openURLCmd(url)
}

var runBrowserCommand = (*exec.Cmd).Run

var openBrowser = func(url string) error {
	return runBrowserCommand(browserOpenCmd(url))
}

func browserOpenCmd(url string) *exec.Cmd {
	return browserOpenCmdForOS(runtime.GOOS, url)
}

func browserOpenCmdForOS(goos, url string) *exec.Cmd {
	if goos == "darwin" {
		return exec.Command("open", url)
	}
	if goos == "linux" {
		return exec.Command("xdg-open", url)
	}
	return exec.Command("cmd", "/c", "start", url)
}

func (a *App) currentRepo() model.RepoStatus {
	filtered := a.filteredRepos()
	if len(filtered) == 0 || a.selectedIndex < 0 || a.selectedIndex >= len(filtered) {
		return model.RepoStatus{}
	}
	return filtered[a.selectedIndex]
}

func (a *App) currentRepoPath() string {
	return a.currentRepo().Path
}

func (a *App) filteredRepos() []model.RepoStatus {
	if strings.TrimSpace(a.filterText) == "" {
		return a.repos
	}
	needle := strings.ToLower(strings.TrimSpace(a.filterText))
	out := make([]model.RepoStatus, 0, len(a.repos))
	for _, r := range a.repos {
		if strings.Contains(strings.ToLower(r.Name), needle) {
			out = append(out, r)
		}
	}
	return out
}

func (a *App) workspaceCheckCmd() tea.Cmd {
	cmds := make([]tea.Cmd, 0, len(a.workspaces))
	for _, wsName := range a.workspaces {
		if a.workspaceChecking[wsName] {
			continue
		}
		a.workspaceChecking[wsName] = true
		paths := append([]string(nil), a.cfg.Global.Workspaces[wsName]...)
		cmds = append(cmds, a.workspaceCheckOneCmd(wsName, paths))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (a *App) workspaceCheckOneCmd(wsName string, paths []string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		repos, err := a.scanWorkspaceRepos(paths)
		if err != nil || len(repos) == 0 {
			return workspaceCheckDoneMsg{workspace: wsName, hasUpdate: false}
		}

		// For performance, only sample up to 3 repos per workspace.
		maxCheck := min(3, len(repos))

		updateFound := false
		for _, repo := range repos[:maxCheck] {
			if a.git.HasRemoteUpdate(ctx, repo.Path) {
				updateFound = true
				break
			}
		}

		return workspaceCheckDoneMsg{workspace: wsName, hasUpdate: updateFound}
	}
}

func (a *App) reloadGlobalConfigCmd() tea.Cmd {
	return func() tea.Msg {
		global, err := config.LoadGlobalConfig()
		return configReloadedMsg{global: global, err: err}
	}
}

func (a *App) applyGlobalConfig(global config.GlobalConfig) {
	selectedName := ""
	if a.selectedWsIndex >= 0 && a.selectedWsIndex < len(a.workspaces) {
		selectedName = a.workspaces[a.selectedWsIndex]
	}

	a.cfg.Global = global
	a.workspaces = sortedWorkspaceKeys(global.Workspaces)
	a.workspaceCounts = calcWorkspaceCounts(global.Workspaces, a.workspaces)
	a.reconcileWorkspaceRuntimeState(selectedName)
	a.recomputeGrid()
}

func (a *App) reconcileWorkspaceRuntimeState(selectedName string) {
	nextHasUpdate := make(map[string]bool, len(a.workspaces))
	nextChecking := make(map[string]bool, len(a.workspaces))
	for _, ws := range a.workspaces {
		nextHasUpdate[ws] = a.workspaceHasUpdate[ws]
		nextChecking[ws] = false
	}
	a.workspaceHasUpdate = nextHasUpdate
	a.workspaceChecking = nextChecking

	if len(a.workspaces) == 0 {
		a.selectedWsIndex = 0
		a.reposWorkspace = ""
		a.repos = []model.RepoStatus{}
		a.selectedIndex = 0
		a.screen = screenWorkspaces
		return
	}

	if selectedName != "" {
		for i, ws := range a.workspaces {
			if ws == selectedName {
				a.selectedWsIndex = i
				return
			}
		}
	}
	a.selectedWsIndex = clamp(a.selectedWsIndex, 0, len(a.workspaces)-1)
}

func sortedWorkspaceKeys(ws config.WorkspaceMap) []string {
	keys := make([]string, 0, len(ws))
	for k := range ws {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func calcWorkspaceCounts(ws config.WorkspaceMap, keys []string) map[string]int {
	counts := make(map[string]int, len(keys))
	for _, k := range keys {
		repos, _ := workspace.ScanRepos(ws[k])
		counts[k] = len(repos)
	}
	return counts
}

func (a *App) recomputeGrid() {
	availableWidth := max(20, a.width-4)
	minWidth := getResponsiveCardMinWidth(a.width)
	a.columns = computeColumns(availableWidth, minWidth, cardGap)
	a.cardWidth = computeCardWidth(availableWidth, a.columns, cardGap)

	if a.screen == screenWorkspaces {
		if len(a.workspaces) == 0 {
			a.selectedWsIndex = 0
			return
		}
		a.selectedWsIndex = min(a.selectedWsIndex, len(a.workspaces)-1)
		return
	}

	filtered := a.filteredRepos()
	if len(filtered) == 0 {
		a.selectedIndex = 0
		return
	}
	a.selectedIndex = min(a.selectedIndex, len(filtered)-1)
}

func (a *App) setSearch(term string) {
	a.matches = a.matches[:0]
	a.matchIdx = -1
	if strings.TrimSpace(term) == "" {
		return
	}

	searchContent := a.diffContent
	if searchContent == "" && a.diffTree != nil {
		var sb strings.Builder
		for _, f := range a.diffTree.Files {
			sb.WriteString(f.Content)
			sb.WriteString("\n")
		}
		searchContent = sb.String()
	}

	lines := strings.Split(searchContent, "\n")
	for i, line := range lines {
		if strings.Contains(strings.ToLower(line), strings.ToLower(term)) {
			a.matches = append(a.matches, i)
		}
	}
	a.jumpMatch(1)
}

func (a *App) jumpMatch(delta int) {
	if len(a.matches) == 0 {
		return
	}
	a.matchIdx = (a.matchIdx + delta + len(a.matches)) % len(a.matches)
	a.diffViewport.SetYOffset(a.matches[a.matchIdx])
}

func emptyDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	return v
}

func (a *App) pullCurrentCmd(repoPath string) tea.Cmd {
	return func() tea.Msg {
		if repoPath == "" {
			return pullDoneMsg{err: errors.New("no repo selected")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := a.git.Pull(ctx, repoPath)
		return pullDoneMsg{repoPath: repoPath, err: err}
	}
}

func (a *App) pullAllCmd(paths []string) tea.Cmd {
	copied := append([]string(nil), paths...)
	limit := max(1, a.cfg.Concurrency)
	return func() tea.Msg {
		errs := make([]error, len(copied))
		sem := make(chan struct{}, limit)
		var wg sync.WaitGroup
		for i, p := range copied {
			wg.Add(1)
			go func(idx int, repoPath string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				errs[idx] = a.git.Pull(ctx, repoPath)
			}(i, p)
		}
		wg.Wait()

		completed := 0
		failed := 0
		var lastErr error
		for _, err := range errs {
			if err != nil {
				failed++
				lastErr = err
			} else {
				completed++
			}
		}
		return pullAllDoneMsg{completed: completed, failed: failed, lastErr: lastErr}
	}
}

func dropLastRune(s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return ""
	}
	return string(runes[:len(runes)-1])
}

func truncateLeftWithEllipsis(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	runes := []rune(s)
	suffix := ""
	for _, r := range slices.Backward(runes) {
		next := string(r) + suffix
		if lipgloss.Width(next) > maxWidth-1 {
			break
		}
		suffix = next
	}
	return "…" + suffix
}

var lookPath = exec.LookPath
var execCommand = exec.Command

func (a *App) runLazygitCmd(repoPath string) tea.Cmd {
	// 检查 lazygit 是否可用
	if _, err := lookPath("lazygit"); err != nil {
		return func() tea.Msg {
			return lazygitDoneMsg{err: fmt.Errorf("lazygit 未安装，请先安装 lazygit: https://github.com/jesseduffield/lazygit")}
		}
	}

	c := execCommand("lazygit")
	c.Dir = repoPath
	return tea.ExecProcess(c, lazygitDoneFunc)
}

func lazygitDoneFunc(err error) tea.Msg {
	return lazygitDoneMsg{err: err}
}

type lazygitDoneMsg struct {
	err error
}
