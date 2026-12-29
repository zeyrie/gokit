package mdblock

import "strings"

// Join joins blocks back into a Markdown text: the Lead, then each block's lines with its absolute indentation (its
// parent's, plus its own Indent) before each line, then its Separator. Lines that are empty, or only a \r, get no
// indentation.
//
// Join(Split(s)) == s, except whitespace that only nests (see the package documentation).
//
// Join trusts the structure of d: Parent and Depth consistent, children right after their parent. It doesn't
// validate it; a Parent that doesn't name an earlier block is taken as none.
func Join(d Doc) string {
	var b strings.Builder
	b.WriteString(d.Lead)
	abs := make([]string, len(d.Blocks))
	for i, blk := range d.Blocks {
		a := blk.Indent
		if blk.Parent >= 0 && blk.Parent < i {
			a = abs[blk.Parent] + blk.Indent
		}
		abs[i] = a
		writeIndented(&b, blk.Markdown, a)
		b.WriteString(blk.Separator)
	}
	return b.String()
}

func writeIndented(b *strings.Builder, markdown, abs string) {
	if abs == "" {
		b.WriteString(markdown)
		return
	}
	for i, line := range strings.Split(markdown, "\n") {
		if i > 0 {
			b.WriteByte('\n')
		}
		if line != "" && line != "\r" {
			b.WriteString(abs)
		}
		b.WriteString(line)
	}
}
