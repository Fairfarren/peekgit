package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/Fairfarren/peekgit/internal/model"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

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

func (a *App) buildStartTabsHeader() (string, string) {
	header := titleStyle.Render("PeekGit - Workspaces")
	switch a.startTab {
	case startTabPR:
		if len(a.startPRs) > 0 {
			header += wsPathStyle.Render(fmt.Sprintf(" (%d/%d)", a.startPRIdx+1, len(a.startPRs)))
		}
	case startTabIssue:
		if len(a.startIssues) > 0 {
			header += wsPathStyle.Render(fmt.Sprintf(" (%d/%d)", a.startIssueIdx+1, len(a.startIssues)))
		}
	}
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
		return HelpKeyStyle.Render("Tab") + HelpDescStyle.Render(" 切换页签  ") +
			HelpKeyStyle.Render("1/2/3") + HelpDescStyle.Render(" 快速切换  ") +
			HelpKeyStyle.Render("↑↓←→") + HelpDescStyle.Render(" 选择  ") +
			HelpKeyStyle.Render("r") + HelpDescStyle.Render(" 刷新  ") +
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

func (a *App) viewWorkspaces() string {
	header, tabLine := a.buildStartTabsHeader()
	help := a.buildStartHelpText()
	headerLines := []string{header, tabLine, ""}

	if a.startTab == startTabPR {
		return composeWithFooter(a.width, a.height, a.renderStartPRLines(headerLines), help)
	}
	if a.startTab == startTabIssue {
		return composeWithFooter(a.width, a.height, a.renderStartIssueLines(headerLines), help)
	}
	if len(a.workspaces) == 0 {
		bodyLines := append(headerLines, "无工作区配置，请编辑 ~/.config/peekgit/config.json 或运行 peekgit --workspaces")
		return composeWithFooter(a.width, a.height, bodyLines, help)
	}

	columns := max(1, a.columns)
	rows := buildCardRows(a.workspaces, columns, func(ws string, idx int) string {
		return a.renderWorkspaceCard(ws, idx == a.selectedWsIndex)
	})
	visibleRows := visibleCardRows(rows, cardWindow{height: a.height - len(headerLines) - 2, selectedRow: a.selectedWsIndex / columns})

	bodyLines := append(headerLines, visibleRows...)
	bodyLines = append(bodyLines, "")
	return composeWithFooter(a.width, a.height, bodyLines, help)
}

func (a *App) renderWorkspaceCard(name string, selected bool) string {
	s := getBorderStyle(selected).Width(a.cardWidth)
	innerWidth := max(1, a.cardWidth-4)

	var indicator string
	indicatorWidth := 0
	if a.workspaceChecking[name] {
		indicator = " " + a.spinner.View()
		indicatorWidth = 1 + lipgloss.Width(a.spinner.View())
	} else if a.workspaceHasUpdate[name] {
		indicator = " " + dirtyStyle.Render("↓")
		indicatorWidth = 2
	}

	nameStr := CardHeaderStyle.Render(truncateWithEllipsis(name, max(1, innerWidth-indicatorWidth)))
	countStr := labelDimStyle.Render(truncateWithEllipsis(fmt.Sprintf("%d repos", a.workspaceCounts[name]), innerWidth))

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
	idWidth := maxIDWidth(a.startPRs, func(it model.AccountPullRequestItem) int { return it.Number })
	listLines := append([]string{}, lines...)
	listLines = append(listLines, renderTableHeaderLine(startPRTableHeader(a.width, idWidth)))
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
	idWidth := maxIDWidth(a.startIssues, func(it model.AccountIssueItem) int { return it.Number })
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
		line := issueTableRow(a.width, idWidth, is.Number, "["+is.RepoFull+"] "+accountIssueRelationTag(is)+is.Title, []string{labelText}, is.UpdatedAt)
		listLines = append(listLines, renderSelectableLine(line, i == a.startIssueIdx))
	}
	return listLines
}

func accountIssueRelationTag(is model.AccountIssueItem) string {
	switch {
	case is.CreatedByMe && is.AssignedToMe:
		return "[我创建+指派我] "
	case is.CreatedByMe:
		return "[我创建] "
	case is.AssignedToMe:
		return "[指派我] "
	default:
		return ""
	}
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
