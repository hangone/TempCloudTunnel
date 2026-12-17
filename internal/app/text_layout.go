package app

import (
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

func newTextOutput(writer io.Writer, command, mode string) textOutput {
	out := textOutput{writer: writer, command: command}
	out.color = terminalColorEnabled(writer, mode)
	if file, ok := writer.(*os.File); ok && writerIsTerminal(file) {
		width, _, err := term.GetSize(int(file.Fd()))
		if err != nil || width < 1 {
			width = 80
		}
		out.width = width
	}
	return out
}

func (out *textOutput) style(code, text string) string {
	if !out.color || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (out *textOutput) heading(title string) {
	out.print(out.style("36", title) + "\n")
}

func (out *textOutput) verdict(healthy bool, text string) {
	out.print(out.style(boolLabel(healthy, "32", "33"), text) + "\n")
}

func (out *textOutput) next(action string) {
	if out.inPanel || action == "" {
		return
	}
	if out.width > 0 && panelTextWidth("下一步："+action) > out.width {
		out.heading("下一步：")
		out.line("  ", action)
		return
	}
	out.line(out.style("36", "下一步："), action)
}

func (out *textOutput) columns(lines [][]string, table bool) {
	if len(lines) == 0 {
		return
	}
	clean := make([][]string, len(lines))
	columnCount := 0
	for lineIndex, line := range lines {
		row := make([]string, len(line))
		for index, cell := range line {
			row[index] = strings.ReplaceAll(sanitizePanelText(cell), "\n", " ")
		}
		clean[lineIndex] = row
		if len(row) > columnCount {
			columnCount = len(row)
		}
	}
	lines = clean
	widths := make([]int, columnCount)
	for _, line := range lines {
		for index, cell := range line {
			widths[index] = max(widths[index], panelTextWidth(cell))
		}
	}
	visible := len(widths)
	if table && out.width > 0 {
		used := 0
		for index, width := range widths {
			if index > 0 && used+width > out.width {
				visible = index
				break
			}
			used += width + 2
		}
	}
	for number, line := range lines {
		var row strings.Builder
		shown := min(visible, len(line))
		for index, cell := range line[:shown] {
			row.WriteString(cell)
			if index+1 < shown {
				row.WriteString(strings.Repeat(" ", max(0, widths[index]-panelTextWidth(cell))+2))
			}
		}
		text := strings.TrimRight(row.String(), " ")
		if table && number == 0 {
			out.heading(text)
			continue
		}
		out.print(text + "\n")
		if visible < len(line) {
			labels := make([]string, 0, len(line)-visible)
			for index := visible; index < len(line); index++ {
				label := ""
				if len(lines[0]) > index {
					label = lines[0][index]
				}
				labels = append(labels, label)
			}
			out.continuation(labels, line[visible:])
		}
	}
}

func (out *textOutput) continuation(labels, values []string) {
	line := ""
	for index, value := range values {
		if value == "" {
			continue
		}
		label := ""
		if index < len(labels) {
			label = labels[index]
		}
		field := label + " " + value
		if label == "对应命令" || label == "说明" {
			field = value
		}
		if label == "名称" || label == "镜像" {
			field = panelClip(field, out.width-2)
		}
		if line != "" && out.width > 0 && panelTextWidth(line)+2+panelTextWidth(field) > out.width {
			out.print(line + "\n")
			line = ""
		}
		line += "  " + field
	}
	out.line("", line)
}

func panelTextWidth(value string) int {
	width := 0
	for rest := value; rest != ""; {
		size, cells := nextPanelCluster(rest)
		if size <= 0 {
			break
		}
		width += cells
		rest = rest[size:]
	}
	return width
}

func nextPanelCluster(value string) (int, int) {
	if value == "" {
		return 0, 0
	}
	first, size := utf8.DecodeRuneInString(value)
	runes := []rune{first}
	end := size
	for end < len(value) {
		next, nextSize := utf8.DecodeRuneInString(value[end:])
		if !panelJoinsCluster(runes, next) {
			break
		}
		runes = append(runes, next)
		end += nextSize
	}
	return end, panelClusterWidth(runes)
}

func panelJoinsCluster(cluster []rune, next rune) bool {
	last := cluster[len(cluster)-1]
	if last == '\r' && next == '\n' {
		return true
	}
	if next == '\n' || next == '\r' {
		return false
	}
	if next == 0x200d || isPanelGraphemeExtend(next) {
		return true
	}
	if last == 0x200d {
		return isPanelEmojiCapable(next) && panelClusterHasEmojiBase(cluster)
	}
	if isPanelRegionalIndicator(next) && isPanelRegionalIndicator(last) {
		count := 0
		for index := len(cluster) - 1; index >= 0 && isPanelRegionalIndicator(cluster[index]); index-- {
			count++
		}
		return count%2 == 1
	}
	return isPanelHangulJoin(last, next)
}

func panelClusterHasEmojiBase(cluster []rune) bool {
	for index := len(cluster) - 2; index >= 0; index-- {
		r := cluster[index]
		if r == 0x200d || r == 0xfe0f || r == 0xfe0e || r == 0x20e3 || isPanelGraphemeExtend(r) {
			continue
		}
		return isPanelEmojiCapable(r)
	}
	return false
}

func panelClusterWidth(cluster []rune) int {
	if len(cluster) == 0 {
		return 0
	}
	base := rune(-1)
	baseWidth := 0
	regionalCount := 0
	var vs15, vs16, keycap, zwj, emojiPresentation, emojiCapable, modifierOrTag bool
	for _, r := range cluster {
		switch {
		case r == 0xfe0f:
			vs16 = true
			continue
		case r == 0xfe0e:
			vs15 = true
			continue
		case r == 0x20e3:
			keycap = true
			continue
		case r == 0x200d:
			zwj = true
			continue
		case isPanelRegionalIndicator(r):
			regionalCount++
			continue
		case isPanelEmojiModifier(r) || isPanelTag(r):
			modifierOrTag = true
			continue
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.M, unicode.Cf) {
			continue
		}
		if base < 0 {
			base = r
		}
		if width := panelSingleRuneWidth(r); width > baseWidth {
			baseWidth = width
		}
		if isPanelEmojiPresentation(r) {
			emojiPresentation = true
		}
		if isPanelEmojiCapable(r) {
			emojiCapable = true
		}
	}
	if base < 0 {
		switch {
		case regionalCount >= 2:
			return 2
		case regionalCount == 1:
			return 1
		default:
			return 0
		}
	}
	switch {
	case regionalCount >= 2:
		return 2
	case keycap:
		return 2
	case vs15:
		if emojiCapable {
			return 1
		}
		if isPanelEastAsianWide(base) {
			return 2
		}
		return 1
	case zwj && emojiCapable:
		return 2
	case vs16 && emojiCapable:
		return 2
	case emojiPresentation:
		return 2
	case modifierOrTag && emojiCapable:
		return 2
	case baseWidth > 0:
		return baseWidth
	default:
		return 1
	}
}

func panelSingleRuneWidth(r rune) int {
	switch {
	case r < 0x20 || r >= 0x7f && r < 0xa0:
		return 0
	case unicode.IsControl(r) || unicode.In(r, unicode.M, unicode.Cf):
		return 0
	case isPanelEastAsianWide(r):
		return 2
	default:
		return 1
	}
}

func isPanelEastAsianWide(r rune) bool {
	return r >= 0x1100 && r <= 0x115f || r == 0x2329 || r == 0x232a ||
		r >= 0x2e80 && r <= 0xa4cf && r != 0x303f ||
		r >= 0xac00 && r <= 0xd7a3 || r >= 0xf900 && r <= 0xfaff ||
		r >= 0xfe10 && r <= 0xfe19 || r >= 0xfe30 && r <= 0xfe6f ||
		r >= 0xff01 && r <= 0xff60 || r >= 0xffe0 && r <= 0xffe6 ||
		r >= 0x1b000 && r <= 0x1b2ff || r >= 0x1f300 && r <= 0x1faff ||
		r >= 0x20000 && r <= 0x3fffd
}

func isPanelGraphemeExtend(r rune) bool {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Mc, r) {
		return true
	}
	return r == 0x200c || isPanelEmojiModifier(r) || isPanelTag(r)
}

func isPanelEmojiModifier(r rune) bool {
	return r >= 0x1f3fb && r <= 0x1f3ff
}

func isPanelTag(r rune) bool {
	return r >= 0xe0020 && r <= 0xe007f
}

func isPanelRegionalIndicator(r rune) bool {
	return r >= 0x1f1e6 && r <= 0x1f1ff
}

func isPanelEmojiPresentation(r rune) bool {
	if r >= 0x1f300 && r <= 0x1faff {
		return true
	}
	switch r {
	case 0x231a, 0x231b, 0x23e9, 0x23ea, 0x23eb, 0x23ec, 0x23f0, 0x23f3,
		0x25fd, 0x25fe, 0x2614, 0x2615, 0x2648, 0x2649, 0x264a, 0x264b, 0x264c, 0x264d, 0x264e, 0x264f,
		0x2650, 0x2651, 0x2652, 0x2653, 0x267f, 0x2693, 0x26a1, 0x26aa, 0x26ab,
		0x26bd, 0x26be, 0x26c4, 0x26c5, 0x26ce, 0x26d4, 0x26ea, 0x26f2, 0x26f3,
		0x26f5, 0x26fa, 0x26fd, 0x2705, 0x270a, 0x270b, 0x2728, 0x274c, 0x274e,
		0x2753, 0x2754, 0x2755, 0x2757, 0x2795, 0x2796, 0x2797, 0x27b0, 0x27bf,
		0x2b1b, 0x2b1c, 0x2b50, 0x2b55,
		0x1f004, 0x1f0cf, 0x1f18e, 0x1f191, 0x1f192, 0x1f193, 0x1f194, 0x1f195,
		0x1f196, 0x1f197, 0x1f198, 0x1f199, 0x1f19a:
		return true
	}
	return false
}

func isPanelEmojiCapable(r rune) bool {
	if isPanelEmojiPresentation(r) {
		return true
	}
	switch {
	case r >= 0x1f000 && r <= 0x1faff,
		r >= 0x2600 && r <= 0x27bf,
		r >= 0x2300 && r <= 0x23ff,
		r >= 0x2b00 && r <= 0x2bff,
		r >= 0x2190 && r <= 0x21ff:
		return true
	}
	switch r {
	case 0x00a9, 0x00ae, 0x203c, 0x2049, 0x2122, 0x2139, 0x2328, 0x23cf,
		0x24c2, 0x25b6, 0x25c0, 0x3030, 0x303d, 0x3297, 0x3299:
		return true
	}
	return false
}

func isPanelHangulJoin(last, next rune) bool {
	if isPanelHangulL(last) && (isPanelHangulL(next) || isPanelHangulV(next) || isPanelHangulLV(next) || isPanelHangulLVT(next)) {
		return true
	}
	if (isPanelHangulLV(last) || isPanelHangulV(last)) && (isPanelHangulV(next) || isPanelHangulT(next)) {
		return true
	}
	return (isPanelHangulLVT(last) || isPanelHangulT(last)) && isPanelHangulT(next)
}

func isPanelHangulL(r rune) bool {
	return r >= 0x1100 && r <= 0x115f || r >= 0xa960 && r <= 0xa97c
}

func isPanelHangulV(r rune) bool {
	return r >= 0x1160 && r <= 0x11a7 || r >= 0xd7b0 && r <= 0xd7c6
}

func isPanelHangulT(r rune) bool {
	return r >= 0x11a8 && r <= 0x11ff || r >= 0xd7cb && r <= 0xd7fb
}

func isPanelHangulLV(r rune) bool {
	return r >= 0xac00 && r <= 0xd7a3 && (r-0xac00)%28 == 0
}

func isPanelHangulLVT(r rune) bool {
	return r >= 0xac00 && r <= 0xd7a3 && (r-0xac00)%28 != 0
}
