package mdblock

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
)

// TestSplitJoinSplit checks, for generated documents, that Join gives the text back byte for byte and that Split
// of the joined text gives the same blocks.
func TestSplitJoinSplit(t *testing.T) {
	r := rand.New(rand.NewPCG(114, 2026))
	uneven := 0
	for i := 0; i < 1000; i++ {
		g := &docGen{r: r}
		src := g.doc()
		if g.uneven {
			uneven++
		}
		first := Split(src)
		joined := Join(first)
		if joined != src {
			t.Fatalf("document %d: Join(Split(s)) differs\ndocument: %q\njoined:   %q\nblocks:\n%s", i, src, joined, describe(first.Blocks))
		}
		// This follows from the check above; it stays as a guard should exactness ever be relaxed.
		if again := Split(joined); !reflect.DeepEqual(again, first) {
			t.Fatalf("document %d: Split(Join(Split(s))) differs from Split(s)\ndocument: %q", i, src)
		}
		assertPartition(t, src, first)
		if t.Failed() {
			t.Fatalf("document %d: %q", i, src)
		}
	}
	if uneven == 0 || uneven == 1000 {
		t.Errorf("%d of 1000 documents had uneven indentation; the generator should make both kinds", uneven)
	}
}

// docGen generates Markdown documents from fragments. uneven records whether it wrote lines inside nested items
// that don't start with their item's indentation, or whitespace-only lines there (lazy lines, mixed indentation,
// spaces on blank lines), which Split has to handle without losing a byte.
type docGen struct {
	r      *rand.Rand
	b      strings.Builder
	uneven bool
}

var words = []string{"alpha", "beta", "gamma", "note", "sync", "*em*", "`code`", "**bold**", "[link](https://example.com)", "done", "7", "x_y"}

func (g *docGen) words() string {
	n := 1 + g.r.IntN(5)
	w := make([]string, n)
	for i := range w {
		w[i] = words[g.r.IntN(len(words))]
	}
	return strings.Join(w, " ")
}

func (g *docGen) pick(options ...string) string { return options[g.r.IntN(len(options))] }

func (g *docGen) doc() string {
	if g.r.IntN(10) == 0 {
		g.b.WriteString(g.pick("", "\n", "\n  \n"))
	}
	if g.r.IntN(15) == 0 {
		g.b.WriteString("---\ntitle: " + g.words() + "\n---\n")
	}
	afterList := false
	for n := 1 + g.r.IntN(8); n > 0; n-- {
		if afterList {
			// A blank line ends the list, and the next fragment doesn't start indented, so nothing becomes a lazy
			// line or a continuation of the last item by accident.
			g.b.WriteString(g.pick("\n", "\n  \n", "\n\t\n", "\n\n"))
		}
		afterList = g.fragment(afterList)
		if n > 1 {
			g.b.WriteString(g.pick("\n", "\n\n", "\n\n\n", "\n   \n"))
		}
	}
	g.b.WriteString(g.pick("", "\n", "\n", "\n\n", "\r\n"))
	return g.b.String()
}

// fragment writes one top-level fragment without a final newline and says whether it was a list.
func (g *docGen) fragment(afterList bool) bool {
	switch k := g.r.IntN(12); {
	case k < 3:
		g.list(0, "", g.pick("- ", "* ", "+ ", "1. ", "1) "))
		return true
	case k == 3:
		g.b.WriteString(g.words() + "\n" + g.words())
	case k == 4:
		g.b.WriteString(strings.Repeat("#", 1+g.r.IntN(6)) + " " + g.words())
	case k == 5:
		g.b.WriteString(g.words() + "\n" + g.pick("===", "---"))
	case k == 6:
		fence := g.pick("```", "~~~")
		g.b.WriteString(fence + g.pick("", "go", " python x") + "\n" + g.words() + "\n\n  " + g.words() + "\n" + fence)
	case k == 7 && !afterList:
		g.b.WriteString("    " + g.words() + "\n\n\t" + g.words())
	case k == 7, k == 8:
		g.b.WriteString("| a | b |\n|---|:-:|")
		for i := g.r.IntN(4); i > 0; i-- {
			g.b.WriteString("\n| " + g.words() + " | " + g.words() + " |")
		}
	case k == 9:
		g.b.WriteString("> " + g.words() + "\n> - " + g.words() + "\n>   - " + g.words())
	case k == 10:
		g.b.WriteString(g.pick("***", "___", "<div>\n"+g.words()+"\n</div>", "[ref]: https://example.com", "![alt](a.png)", "[![alt](a.png)](https://example.com)"))
	default:
		g.b.WriteString(g.words())
	}
	return false
}

// list writes the items of one list at indentation abs, with nested lists below them.
func (g *docGen) list(depth int, abs, marker string) {
	for n := 1 + g.r.IntN(3); n > 0; n-- {
		g.item(depth, abs, marker)
		if n > 1 {
			sep := g.pick("\n", "\n", "\n\n", "\n  \n")
			if depth >= maxDepth && sep == "\n  \n" {
				// Items below the 8th level are in their ancestor's text, so the spaces are inside a nested block.
				g.uneven = true
			}
			g.b.WriteString(sep)
		}
	}
}

func (g *docGen) item(depth int, abs, marker string) {
	content := strings.Repeat(" ", len(marker)) // relative to abs
	g.b.WriteString(abs + marker + g.pick("", "", "[ ] ", "[x] ") + g.words())
	if g.r.IntN(4) == 0 {
		g.b.WriteString("\n" + abs + content + g.words())
	}
	if depth > 0 && g.r.IntN(60) == 0 {
		g.b.WriteString("\n" + g.words()) // a lazy line
		g.uneven = true
	}
	if strings.Contains(abs, "\t") && g.r.IntN(40) == 0 {
		// The same columns as abs, spelled in spaces.
		g.b.WriteString("\n" + strings.Repeat(" ", columns(abs)) + content + g.words())
		g.uneven = true
	}
	if g.r.IntN(5) == 0 {
		blank := ""
		if depth > 0 && g.r.IntN(4) == 0 {
			blank = "  "
			g.uneven = true
		}
		g.b.WriteString("\n" + blank + "\n" + abs + content + g.words())
	}
	if depth < 9 && g.r.IntN(3) == 0 {
		g.b.WriteString(g.pick("\n", "\n", "\n\n"))
		g.list(depth+1, abs+g.childIndent(abs, len(marker)), g.pick("- ", "* ", "+ ", "1. ", "1) "))
	}
}

// childIndent is a valid indentation for a nested list under an item at abs with a marker of width w: the content
// column, one more space, or a tab when it lands within the item's content.
func (g *docGen) childIndent(abs string, w int) string {
	options := []string{strings.Repeat(" ", w), strings.Repeat(" ", w+1)}
	if c := columns(abs); 4-c%4 >= w && 4-c%4 <= w+3 {
		options = append(options, "\t")
	}
	return options[g.r.IntN(len(options))]
}

// columns is the width of leading whitespace, with tabs to the next multiple of 4.
func columns(ws string) int {
	col := 0
	for i := 0; i < len(ws); i++ {
		col = advance(col, ws[i])
	}
	return col
}
