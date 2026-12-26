package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/Fairfarren/peekgit/internal/model"
	"github.com/Fairfarren/peekgit/internal/workspace"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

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
			a.repoPulling[repo.Path] = true
			return a.pullCurrentCmd(repo.Path)
		}
	case "F":
		if len(a.repos) > 0 {
			paths := make([]string, len(a.repos))
			for i, repo := range a.repos {
				a.repoPulling[repo.Path] = true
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

func (a *App) buildHomeHeaderLines() []string {
	wsName := ""
	if 0 <= a.selectedWsIndex && a.selectedWsIndex < len(a.workspaces) {
		wsName = a.workspaces[a.selectedWsIndex]
	}
	header := titleStyle.Render("PeekGit")
	if wsName != "" {
		header += "  " + wsPathStyle.Render(fmt.Sprintf("[%s]", wsName))
	}
	tokenState := tokenBadStyle.Render("token: unauth")
	if a.gh.Authenticated() {
		tokenState = tokenOKStyle.Render("token: github ✓")
	}
	lines := []string{header, tokenState}
	lines = a.appendFilterStatusLine(lines)
	if a.errText != "" {
		lines = append(lines, ErrorBannerStyle.Render("⚠ "+a.errText))
	}
	if a.loading {
		lines = append(lines, a.spinner.View()+" 刷新中...")
	}
	return lines
}

func (a *App) appendFilterStatusLine(lines []string) []string {
	if !a.filterMode && strings.TrimSpace(a.filterText) != "" {
		filtered := len(a.filteredRepos())
		return append(lines, searchInfoStyle.Render(fmt.Sprintf("过滤: %s (%d/%d)", strings.TrimSpace(a.filterText), filtered, len(a.repos))))
	}
	return lines
}

func (a *App) buildHomeHelpText() string {
	if a.filterMode {
		return searchInfoStyle.Render("过滤中: ") + a.filterText +
			HelpDescStyle.Render("  (") + HelpKeyStyle.Render("Enter/ESC") + HelpDescStyle.Render(" 结束)")
	}
	exitDesc := " 返回"
	if a.cfg.WorkspaceMode {
		exitDesc = " 退出"
	}
	return HelpKeyStyle.Render("↑↓←→/hjkl") + HelpDescStyle.Render(" 选择  ") +
		HelpKeyStyle.Render("Space") + HelpDescStyle.Render(" 进入  ") +
		HelpKeyStyle.Render("/") + HelpDescStyle.Render(" 过滤  ") +
		HelpKeyStyle.Render("r") + HelpDescStyle.Render(" 刷新  ") +
		HelpKeyStyle.Render("f") + HelpDescStyle.Render(" pull  ") +
		HelpKeyStyle.Render("F") + HelpDescStyle.Render(" pull全部  ") +
		HelpKeyStyle.Render("g") + HelpDescStyle.Render(" lazygit  ") +
		HelpKeyStyle.Render("q/ESC") + HelpDescStyle.Render(exitDesc)
}

func (a *App) viewHome() string {
	columns := max(1, a.columns)
	help := a.buildHomeHelpText()
	headerLines := a.buildHomeHeaderLines()
	repos := a.filteredRepos()

	if a.loading && len(repos) == 0 {
		bodyLines := append(headerLines, a.spinner.View()+" 刷新中...", "")
		return composeWithFooter(a.width, a.height, bodyLines, help)
	}
	if len(repos) == 0 {
		bodyLines := append(headerLines, "没有仓库（可调整过滤条件）")
		return composeWithFooter(a.width, a.height, bodyLines, help)
	}

	selectedIdx := clamp(a.selectedIndex, 0, len(repos)-1)
	rows := buildCardRows(repos, columns, func(repo model.RepoStatus, idx int) string {
		return a.renderCard(repo, idx == selectedIdx)
	})
	visibleRows := visibleCardRows(rows, cardWindow{height: a.height - len(headerLines) - 2, selectedRow: selectedIdx / columns})
	bodyLines := append(headerLines, visibleRows...)
	return composeWithFooter(a.width, a.height, bodyLines, help)
}

func (a *App) renderCard(repo model.RepoStatus, selected bool) string {
	s := getBorderStyle(selected).Width(a.cardWidth)
	innerWidth := max(1, a.cardWidth-4)

	dirtyStr := ""
	suffixWidth := 0
	if repo.Dirty {
		dirtyStr = TagDirtyStyle.Render(" ✎")
		suffixWidth += 2
	}
	spinnerStr := ""
	if a.repoRefreshing[repo.Path] || a.repoPulling[repo.Path] {
		sp := a.spinner.View()
		spinnerStr = " " + sp
		suffixWidth += 1 + lipgloss.Width(sp)
	}

	nameStr := CardHeaderStyle.Render(truncateWithEllipsis(repo.Name, max(1, innerWidth-suffixWidth)))
	line1 := nameStr + dirtyStr + spinnerStr
	errMark := renderCardErrorMark(repo.Error)
	line2 := renderCardBranchLine(repo, a.cfg.NoGitHub, errMark, innerWidth)
	if a.cfg.NoGitHub {
		return s.Render(line1 + "\n" + line2)
	}
	line3 := renderCardGitHubLine(repo, errMark)

	return s.Render(line1 + "\n" + line2 + "\n" + line3)
}

func renderCardErrorMark(repoErr model.RepoError) string {
	if repoErr == "" {
		return ""
	}
	return errStyle.Render(" !" + string(repoErr))
}

func renderCardBranchLine(repo model.RepoStatus, noGitHub bool, errMark string, innerWidth int) string {
	syncSym := model.SyncSymbol(repo.Sync, repo.Ahead, repo.Behind)
	branchAvail := max(1, innerWidth-lipgloss.Width("branch: ")-2-lipgloss.Width(syncSym))
	inlineErr := noGitHub && errMark != ""
	if inlineErr {
		branchAvail = max(1, branchAvail-lipgloss.Width(" !"+string(repo.Error)))
	}
	line := labelDimStyle.Render("branch: ") + truncateWithEllipsis(repo.Branch, branchAvail) + "  " + renderSyncColored(repo.Sync, repo.Ahead, repo.Behind)
	if inlineErr {
		line += errMark
	}
	return line
}

func renderCardGitHubLine(repo model.RepoStatus, errMark string) string {
	pr := "-"
	if repo.PROpen != nil {
		pr = fmt.Sprintf("%d", *repo.PROpen)
	}
	issue := "-"
	if repo.IssueOpen != nil {
		issue = fmt.Sprintf("%d", *repo.IssueOpen)
	}
	return TagStyle.Render("PR ") + pr + "  " + TagStyle.Render("Issues ") + issue + errMark
}

func (a *App) handleRefreshDone(m refreshDoneMsg) tea.Cmd {
	if m.seq != a.refreshSeq {
		return nil
	}
	if m.err != nil {
		a.loading = false
		a.repoRefreshPending = 0
		a.repoRefreshing = make(map[string]bool)
		a.repoRefreshSeq = make(map[string]int)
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
	a.repoRefreshSeq = make(map[string]int, len(a.repos))
	a.repoRefreshPending = 0
	cmds := make([]tea.Cmd, 0, len(a.repos))
	for _, repo := range a.repos {
		a.repoRefreshing[repo.Path] = true
		a.repoRefreshPending++
		cmds = append(cmds, a.refreshRepoCmd(repoRefreshReq{seq: seq, name: repo.Name, path: repo.Path}))
	}
	return cmds
}

func (a *App) handleRepoRefreshDone(m repoRefreshDoneMsg) tea.Cmd {
	if m.seq != a.refreshSeq || m.repoSeq != a.repoRefreshSeq[m.status.Path] {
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

func (a *App) updateRepoStatus(status model.RepoStatus) {
	for i := range a.repos {
		if a.repos[i].Path != status.Path {
			continue
		}
		a.repos[i] = status
		return
	}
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

func dropLastRune(s string) string {
	runes := []rune(s)
	if len(runes) == 0 {
		return ""
	}
	return string(runes[:len(runes)-1])
}
