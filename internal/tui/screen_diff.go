package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func (a *App) handleDiffGlobalKey(key string, isSimpleMode bool) bool {
	switch key {
	case "q", "esc":
		a.screen = a.diffSourceScreen
		return true
	case "tab":
		if !isSimpleMode {
			a.diffFocusLeft = !a.diffFocusLeft
		}
		return true
	case "right", "l":
		a.diffFocusLeft = false
		return true
	case "left", "h":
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
	case "enter":
		a.diffFocusLeft = false
	}
}

func (a *App) updateDiff(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return a, tea.Quit
	}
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

func (a *App) handleMouseMsg(m tea.MouseMsg) bool {
	if a.screen != screenDiff {
		return false
	}
	switch m.Button {
	case tea.MouseButtonWheelUp:
		a.diffViewport.LineUp(3)
		return true
	case tea.MouseButtonWheelDown:
		a.diffViewport.LineDown(3)
		return true
	}
	return false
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

func (a *App) calculateDiffPanelDimensions() (int, int, int) {
	leftWidth := max(25, a.width*3/10)
	rightWidth := a.width - leftWidth - 4
	rightWidth = max(40, rightWidth)
	leftWidth = max(25, a.width-rightWidth-4)
	contentHeight := max(3, a.height-3)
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
		HelpKeyStyle.Render("←→/hl/Tab") + HelpDescStyle.Render("切换面板  ") +
		HelpKeyStyle.Render("ctrl+u/d") + HelpDescStyle.Render("滚动  ") +
		HelpKeyStyle.Render("q/ESC") + HelpDescStyle.Render("返回  ") +
		cursorStyle.Render("●") + HelpDescStyle.Render(fmt.Sprintf(" %d files", fileCount))
}

func (a *App) viewDiff() string {
	if a.diffLoading {
		help := HelpKeyStyle.Render("q/ESC") + HelpDescStyle.Render(" 返回")
		return composeWithFooter(a.width, a.height, []string{a.spinner.View() + " 加载 diff 中..."}, help)
	}
	if a.height <= 1 {
		return composeWithFooter(a.width, a.height, nil, HelpKeyStyle.Render("q/ESC")+HelpDescStyle.Render(" 返回"))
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
	return composeWithFooter(a.width, a.height, strings.Split(panels, "\n"), help)
}

// viewDiffSimple renders a simple single-panel diff view for small screens
func (a *App) viewDiffSimple() string {
	header := diffHeaderStyle.Render("Diff")
	help := HelpKeyStyle.Render("ctrl+u/d") + HelpDescStyle.Render(" 滚动  ") + HelpKeyStyle.Render("q/ESC") + HelpDescStyle.Render(" 返回")

	headerLines := []string{header}
	bodyLines := append(headerLines, strings.Split(a.diffViewport.View(), "\n")...)
	return composeWithFooter(a.width, a.height, bodyLines, help)
}

func (a *App) collectDiffTreeLines() []treeLine {
	var treeLines []treeLine
	fileCounter := 0
	a.buildTreeLines(a.diffTree.Tree, 0, &treeLines, &fileCounter)
	return treeLines
}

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
