package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

func buildCardRows[T any](items []T, columns int, render func(item T, idx int) string) []string {
	rows := make([]string, 0)
	index := 0
	for group := range slices.Chunk(items, columns) {
		cards := make([]string, 0, len(group))
		for _, item := range group {
			cards = append(cards, render(item, index))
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

func calculateScrollWindow(itemCount, selectedIdx, height int) (int, int) {
	height = min(itemCount, height)
	start := clamp(selectedIdx-height/2, 0, itemCount-height)
	return start, start + height
}

func maxIDWidth[T any](items []T, number func(T) int) int {
	maxW := lipgloss.Width("ID")
	for _, it := range items {
		w := lipgloss.Width(fmt.Sprintf("#%d", number(it)))
		maxW = max(maxW, w)
	}
	return max(4, maxW)
}

func issueTableHeader(totalWidth int, idWidth int) string {
	return formatTableHeader(totalWidth, idWidth, "LABELS")
}

func detailPRTableHeader(totalWidth int, idWidth int) string {
	return formatTableHeader(totalWidth, idWidth, "AUTHOR")
}

func startPRTableHeader(totalWidth int, idWidth int) string {
	return formatTableHeader(totalWidth, idWidth, "STATUS")
}

func formatTableHeader(totalWidth int, idWidth int, thirdCol string) string {
	titleW, labelsW, updatedW := issueTableColumnWidths(totalWidth, idWidth)
	return formatIssueTableRow(idWidth, titleW, labelsW, updatedW, "ID", "TITLE", thirdCol, "UPDATED")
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

func ciIcon(ciStatus string) string {
	switch strings.ToUpper(strings.TrimSpace(ciStatus)) {
	case "SUCCESS":
		return "✓"
	case "FAILURE", "ERROR":
		return "✗"
	case "PENDING":
		return "…"
	default:
		return "-"
	}
}

func prStartLabelSummary(stateLabel string, ciStatus string) string {
	state := strings.TrimSpace(stateLabel)
	if state == "" {
		state = "OPEN"
	}
	return state + " · " + ciIcon(ciStatus)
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
	labelsWidth = 16
	updatedWidth = 12
	gapTotal := 6
	titleWidth = totalWidth - idWidth - labelsWidth - updatedWidth - gapTotal

	minTitle := 20
	minLabels := 10
	minUpdated := 10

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

func formatRelativeTime(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t).Abs()
	if d < time.Minute {
		return "刚刚"
	}
	if d < time.Hour {
		return fmt.Sprintf("%d分钟前", int(d/time.Minute))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%d小时前", int(d/time.Hour))
	}
	if d < 30*24*time.Hour {
		return fmt.Sprintf("%d天前", int(d/(24*time.Hour)))
	}
	if d < 365*24*time.Hour {
		return fmt.Sprintf("%d个月前", int(d/(30*24*time.Hour)))
	}
	return fmt.Sprintf("%d年前", int(d/(365*24*time.Hour)))
}

func emptyDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	return v
}

func composeWithFooter(width int, height int, bodyLines []string, footer string) string {
	if height <= 0 {
		return ""
	}

	barStyle := HelpBarStyle
	if width > 0 {
		barStyle = barStyle.Width(width).MaxWidth(width).MaxHeight(1)
	}
	styledFooter := barStyle.Render(footer)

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
