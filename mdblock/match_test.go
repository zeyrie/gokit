package mdblock

import (
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestMatch(t *testing.T) {
	const base = "# Title\n\nfirst\n\nsecond\n\nthird\n"
	same := func(i int) Pair { return Pair{Old: i} }
	changed := func(i int) Pair { return Pair{Old: i, Changed: true} }
	added := Pair{Old: -1}

	tests := []struct {
		name     string
		old, new string
		want     []Pair
	}{
		{"unchanged", base, base, []Pair{same(0), same(1), same(2), same(3)}},
		{
			"unchanged with nesting",
			"- a\n  - b\n    - c\n- d\n", "- a\n  - b\n    - c\n- d\n",
			[]Pair{same(0), same(1), same(2), same(3)},
		},
		{"one paragraph edited", base, "# Title\n\nfirst\n\nsecond, edited\n\nthird\n", []Pair{same(0), same(1), changed(2), same(3)}},
		{"inserted at the start", base, "intro\n\n" + base, []Pair{added, same(0), same(1), same(2), same(3)}},
		{"inserted in the middle", base, "# Title\n\nfirst\n\n- new item\n\nsecond\n\nthird\n", []Pair{same(0), same(1), added, same(2), same(3)}},
		{"inserted at the end", base, base + "\nfourth\n", []Pair{same(0), same(1), same(2), same(3), added}},
		{"deleted", base, "# Title\n\nfirst\n\nthird\n", []Pair{same(0), same(1), same(3)}},
		{
			// The documented choice: the block that moved up keeps its pair; the other one is new.
			"two blocks swapped",
			base, "# Title\n\nsecond\n\nfirst\n\nthird\n",
			[]Pair{same(0), same(2), added, same(3)},
		},
		{"kind changed from paragraph to heading", base, "# Title\n\n## first\n\nsecond\n\nthird\n", []Pair{same(0), added, same(2), same(3)}},
		{
			"edited blocks pair in order by kind",
			base, "# Title\n\nfirst, edited\n\n> a quote\n\nsecond, edited\n\nthird\n",
			[]Pair{same(0), changed(1), added, changed(2), same(3)},
		},
		{
			"a nested item edited",
			"- a\n  - b\n- c\n", "- a\n  - b, edited\n- c\n",
			[]Pair{same(0), changed(1), same(2)},
		},
		{
			"whole rewrite with different kinds",
			base, "- one\n- two\n\n> quote\n\n***\n",
			[]Pair{added, added, added, added},
		},
		{"everything removed", base, "", []Pair{}},
		{"everything new", "", base, []Pair{added, added, added, added}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old, edited := Split(tt.old).Blocks, Split(tt.new).Blocks
			got := Match(old, edited)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Match = %+v, want %+v", got, tt.want)
			}
			if again := Match(old, edited); !reflect.DeepEqual(again, got) {
				t.Errorf("Match isn't deterministic: %+v, then %+v", got, again)
			}
		})
	}
}

func TestMatchLarge(t *testing.T) {
	r := rand.New(rand.NewPCG(2000, 2000))
	gen := func(n int) []Block {
		blocks := make([]Block, n)
		kinds := []Kind{Paragraph, Heading, ListItem, Code}
		for i := range blocks {
			blocks[i] = Block{Kind: kinds[r.IntN(len(kinds))], Markdown: "block " + strconv.Itoa(r.IntN(300)), Parent: -1}
		}
		return blocks
	}
	old, edited := gen(2000), gen(2000)
	// Different first and last blocks, so the whole slices are the middle.
	old[0].Markdown, edited[0].Markdown = "old start", "new start"
	old[1999].Markdown, edited[1999].Markdown = "old end", "new end"

	start := time.Now()
	pairs := Match(old, edited)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Match of 2 000 × 2 000 blocks took %v, want under a second", elapsed)
	}

	if len(pairs) != len(edited) {
		t.Fatalf("got %d pairs for %d blocks", len(pairs), len(edited))
	}
	last, kept := -1, 0
	for i, p := range pairs {
		if p.Old < 0 {
			continue
		}
		kept++
		if p.Old <= last {
			t.Fatalf("pair %d: old index %d after %d; pairs must keep the order", i, p.Old, last)
		}
		last = p.Old
		if old[p.Old].Kind != edited[i].Kind {
			t.Fatalf("pair %d pairs a %s with a %s", i, old[p.Old].Kind, edited[i].Kind)
		}
		if p.Changed != (old[p.Old].Markdown != edited[i].Markdown) {
			t.Fatalf("pair %d: Changed is %v for %q and %q", i, p.Changed, old[p.Old].Markdown, edited[i].Markdown)
		}
	}
	if kept == 0 {
		t.Error("no block kept its pair")
	}
}

func TestHeadingText(t *testing.T) {
	tests := []struct{ in, want string }{
		{"# Title", "Title"},
		{"###### Six", "Six"},
		{"#   Spaced   out   ", "Spaced   out"},
		{"   ## Indented", "Indented"},
		{"# Closed #", "Closed"},
		{"## Closed ####   ", "Closed"},
		{"# Not closed#", "Not closed#"},
		{"# Escaped \\#", "Escaped \\#"},
		{"# *Inline* `code`", "*Inline* `code`"},
		{"#", ""},
		{"# #", ""},
		{"#\tTab", "Tab"},
		{"# Windows\r", "Windows"},
		{"Setext\n===", "Setext"},
		{"Setext two\n---", "Setext two"},
		{"  Two lines  \n  of title\n----", "Two lines of title"},
		{"Windows\r\n===\r", "Windows"},
		{"#hashtag\n===", "#hashtag"},
		{"####### seven is no ATX\n---", "####### seven is no ATX"},
	}
	for _, tt := range tests {
		if got := HeadingText(tt.in); got != tt.want {
			t.Errorf("HeadingText(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestChildIndent(t *testing.T) {
	tests := []struct {
		markdown string
		want     string
	}{
		{"- a", "  "},
		{"* a", "  "},
		{"+ a", "  "},
		{"1. a", "   "},
		{"1) a", "   "},
		{"10. a", "    "},
		{"- [ ] task", "  "},
		{"1. [x] task", "   "},
		{"-   a", "    "},
		{"-     code", "  "},
		{"-", "  "},
		{"-   ", "  "},
		{"-\ta", "    "},
		{" - a", "   "},
		{"   1. a", "      "},
		{"- a\n  more", "  "},
		{"- a\r", "  "},
	}
	for _, tt := range tests {
		if got := ChildIndent(Block{Kind: ListItem, Markdown: tt.markdown}); got != tt.want {
			t.Errorf("ChildIndent(%q) = %q, want %q", tt.markdown, got, tt.want)
		}
	}
	if got := ChildIndent(Block{Kind: Paragraph, Markdown: "- not an item"}); got != "" {
		t.Errorf("ChildIndent of a paragraph = %q, want \"\"", got)
	}

	// A child indented with ChildIndent nests under the item.
	for _, md := range []string{"- a", "10. a", "- [ ] a", " - a"} {
		parent := Split(md + "\n").Blocks[0]
		d := Split(md + "\n" + ChildIndent(parent) + "- child\n")
		if len(d.Blocks) != 2 || d.Blocks[1].Parent != 0 || d.Blocks[1].Markdown != "- child" {
			t.Errorf("a child indented with ChildIndent(%q) doesn't nest:\n%s", md, describe(d.Blocks))
		}
	}
}
