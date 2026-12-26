package tui

import (
	"fmt"
	"strings"

	"github.com/Fairfarren/peekgit/internal/model"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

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
	if key == "ctrl+c" {
		return a, tea.Quit
	}
	if key == "q" || key == "esc" || key == "backspace" {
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

func (a *App) handleRemoteLoaded(m remoteLoadedMsg) tea.Cmd {
	if a.currentRepoPath() != m.repoPath {
		return nil
	}
	a.detailLoading = false
	a.prList = m.prs
	a.issues = m.issues
	a.detailPRIdx = clamp(a.detailPRIdx, 0, max(0, len(a.prList)-1))
	a.detailISIdx = clamp(a.detailISIdx, 0, max(0, len(a.issues)-1))
	a.remoteErr = m.remoteErr
	a.updateRepoOpenCounts(m.repoPath, m.prOpen, m.issueOpen)
	return nil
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
	lines := []string{header, strings.Join(tabStrs, "  ") + a.detailProgressText()}
	if a.errText != "" {
		lines = append(lines, ErrorBannerStyle.Render("⚠ "+a.errText))
	}
	if a.remoteErr != "" {
		lines = append(lines, ErrorBannerStyle.Render("⚠ 远端: "+a.remoteErr))
	}
	return lines
}

func (a *App) detailProgressText() string {
	if a.detailTab == tabPR && len(a.prList) > 0 {
		return wsPathStyle.Render(fmt.Sprintf("  (%d/%d)", a.detailPRIdx+1, len(a.prList)))
	}
	if a.detailTab == tabIssue && len(a.issues) > 0 {
		return wsPathStyle.Render(fmt.Sprintf("  (%d/%d)", a.detailISIdx+1, len(a.issues)))
	}
	return ""
}

func (a *App) buildDetailHelpText() string {
	navHint := HelpKeyStyle.Render("Tab/←→") + HelpDescStyle.Render(" 切换页签  ") +
		HelpKeyStyle.Render("1/2") + HelpDescStyle.Render(" 快速切换  ") +
		HelpKeyStyle.Render("↑↓") + HelpDescStyle.Render(" 选择  ")
	refreshHint := HelpKeyStyle.Render("r") + HelpDescStyle.Render(" 刷新  ")
	backHint := HelpKeyStyle.Render("q/ESC") + HelpDescStyle.Render(" 返回")
	if a.detailTab == tabPR {
		return navHint +
			HelpKeyStyle.Render("d") + HelpDescStyle.Render(" diff  ") +
			HelpKeyStyle.Render("o") + HelpDescStyle.Render(" 打开  ") +
			refreshHint + backHint
	}
	return navHint +
		HelpKeyStyle.Render("o") + HelpDescStyle.Render(" 打开  ") +
		refreshHint + backHint
}

func (a *App) buildDetailPRListLines(listHeight int) []string {
	if len(a.prList) == 0 {
		if a.detailLoading {
			return []string{a.spinner.View() + " 加载中..."}
		}
		return []string{"暂无 PR"}
	}
	idWidth := maxIDWidth(a.prList, func(it model.PullRequestItem) int { return it.Number })
	listLines := []string{renderTableHeaderLine(detailPRTableHeader(a.width, idWidth))}
	itemHeight := max(0, listHeight-1)
	start, end := calculateScrollWindow(len(a.prList), a.detailPRIdx, itemHeight)
	for i := start; i < end; i++ {
		pr := a.prList[i]
		title := pr.Title
		if pr.Draft {
			title = "[Draft] " + title
		}
		line := prTableRow(
			a.width,
			idWidth,
			pr.Number,
			title+" ["+emptyDash(pr.HeadBranch)+" -> "+emptyDash(pr.BaseBranch)+"]",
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
	idWidth := maxIDWidth(a.issues, func(it model.IssueItem) int { return it.Number })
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
	return composeWithFooter(a.width, a.height, res, subHelp)
}
