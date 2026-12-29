package mdblock

import "strings"

// HeadingText is a heading block's text without its markers: no leading #s and spaces, no closing #s, no setext
// underline line; surrounding space trimmed. Inline Markdown in it stays as written.
func HeadingText(markdown string) string {
	lines := strings.Split(markdown, "\n")
	if t, ok := atxText(strings.TrimSuffix(lines[0], "\r")); ok {
		return t
	}
	if len(lines) > 1 && isUnderline(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	parts := make([]string, 0, len(lines))
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			parts = append(parts, l)
		}
	}
	return strings.Join(parts, " ")
}

// atxText is the text of an ATX heading line, and whether the line is one: up to 3 spaces, 1–6 #s, then a space,
// a tab or the end of the line.
func atxText(line string) (string, bool) {
	t := line
	for i := 0; i < 3 && strings.HasPrefix(t, " "); i++ {
		t = t[1:]
	}
	n := len(t) - len(strings.TrimLeft(t, "#"))
	if n < 1 || n > 6 || (n < len(t) && t[n] != ' ' && t[n] != '\t') {
		return "", false
	}
	t = strings.TrimRight(t[n:], " \t")
	j := len(strings.TrimRight(t, "#"))
	if j < len(t) && (j == 0 || t[j-1] == ' ' || t[j-1] == '\t') {
		t = t[:j]
	}
	return strings.TrimSpace(t), true
}

// isUnderline says whether a line is a setext underline: = or - characters, with optional surrounding space.
func isUnderline(line string) bool {
	t := strings.TrimSpace(line)
	return t != "" && (strings.Trim(t, "=") == "" || strings.Trim(t, "-") == "")
}

// ChildIndent is the indentation a new child of a list item needs: spaces up to the item's content (the marker and
// the spaces after it; "- " gives "  ", "10. " gives "    ", "- [ ] x" gives "  "). Leading spaces before the
// marker count too. For blocks that aren't list items it is "".
//
// As in CommonMark, an item with nothing after its marker, or with more than four columns of space after it, has its
// content one column after the marker.
func ChildIndent(item Block) string {
	if item.Kind != ListItem {
		return ""
	}
	first, _, _ := strings.Cut(item.Markdown, "\n")
	first = strings.TrimSuffix(first, "\r")
	col, i := 0, 0
	for ; i < len(first) && (first[i] == ' ' || first[i] == '\t'); i++ {
		col = advance(col, first[i])
	}
	if i < len(first) && strings.IndexByte("-+*", first[i]) >= 0 {
		i++
		col++
	} else {
		for ; i < len(first) && first[i] >= '0' && first[i] <= '9'; i++ {
			col++
		}
		if i < len(first) && (first[i] == '.' || first[i] == ')') {
			i++
			col++
		}
	}
	marker := col
	for ; i < len(first) && (first[i] == ' ' || first[i] == '\t'); i++ {
		col = advance(col, first[i])
	}
	if i == len(first) || col-marker > 4 {
		col = marker + 1
	}
	return strings.Repeat(" ", col)
}

// advance is the column after a space or a tab at col.
func advance(col int, c byte) int {
	if c == '\t' {
		return col + 4 - col%4
	}
	return col + 1
}
