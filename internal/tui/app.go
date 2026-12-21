package tui

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/Fairfarren/peekgit/internal/config"
	"github.com/Fairfarren/peekgit/internal/gitcli"
	"github.com/Fairfarren/peekgit/internal/model"
	ghprovider "github.com/Fairfarren/peekgit/internal/provider/github"
	"github.com/Fairfarren/peekgit/internal/workspace"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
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
	seq     int
	repoSeq int
	status  model.RepoStatus
}

type repoRefreshReq struct {
	seq     int
	repoSeq int
	name    string
	path    string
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

type configFileState struct {
	exists  bool
	modTime time.Time
	size    int64
}

type configReloadedMsg struct {
	unchanged bool
	state     configFileState
	global    config.GlobalConfig
	err       error
}

type accountRemoteLoadedMsg struct {
	prs      []model.AccountPullRequestItem
	items    []model.AccountIssueItem
	prErr    string
	issueErr string
}

type App struct {
	cfg         config.Config
	configPath  string
	configState configFileState
	git         *gitcli.CLI
	gh          *ghprovider.Client
	width       int
	height      int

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
	repoPulling        map[string]bool
	repoRefreshSeq     map[string]int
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
		wsCounts = map[string]int{wsKeys[0]: len(dedupeRepoDirsByPath(repos))}
	}

	var cfgState configFileState
	if !cfg.WorkspaceMode && cfg.ConfigPath != "" {
		cfgState, _ = readConfigFileState(cfg.ConfigPath)
	}

	initialScreen := screenWorkspaces
	if cfg.WorkspaceMode {
		initialScreen = screenHome
	}

	app := &App{
		cfg:                cfg,
		configPath:         cfg.ConfigPath,
		configState:        cfgState,
		git:                gitcli.New(),
		gh:                 ghprovider.New(context.Background(), cfg.NoGitHub),
		screen:             initialScreen,
		detailTab:          tabPR,
		columns:            1,
		cardWidth:          cardMinWidth,
		workspaces:         wsKeys,
		workspaceCounts:    wsCounts,
		workspaceHasUpdate: make(map[string]bool),
		workspaceChecking:  make(map[string]bool),
		repoRefreshing:     make(map[string]bool),
		repoPulling:        make(map[string]bool),
		repoRefreshSeq:     make(map[string]int),
		startTab:           startTabWorkspace,
		diffTree:           &DiffTree{},
		diffFocusLeft:      true,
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
	if mouseMsg, ok := msg.(tea.MouseMsg); ok {
		a.handleMouseMsg(mouseMsg)
		return a, nil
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
	if m.unchanged {
		return nil
	}
	if m.err != nil {
		a.errText = "配置文件错误: " + m.err.Error()
		return nil
	}
	a.configState = m.state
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

func (a *App) handlePullDone(m pullDoneMsg) tea.Cmd {
	a.repoPulling[m.repoPath] = false
	if m.err != nil {
		a.errText = "pull 失败: " + m.err.Error()
	} else {
		a.errText = ""
	}
	for _, repo := range a.repos {
		if repo.Path == m.repoPath {
			if !a.repoRefreshing[repo.Path] {
				a.repoRefreshing[repo.Path] = true
				a.repoRefreshPending++
			}
			a.repoRefreshSeq[repo.Path]++
			return a.refreshRepoCmd(repoRefreshReq{
				seq:     a.refreshSeq,
				repoSeq: a.repoRefreshSeq[repo.Path],
				name:    repo.Name,
				path:    repo.Path,
			})
		}
	}
	return nil
}

func (a *App) handlePullAllDone(m pullAllDoneMsg) tea.Cmd {
	clear(a.repoPulling)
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
		counts[k] = len(dedupeRepoDirsByPath(repos))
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
