package mdblock

import (
	"strings"
	"testing"
)

func TestSplitKinds(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []Block
	}{
		{"paragraph", "Hello *world*\nsecond line\n", []Block{top(Paragraph, "Hello *world*\nsecond line")}},
		{
			"ATX headings h1 to h6",
			"# One\n\n## Two\n\n### Three\n\n#### Four\n\n##### Five\n\n###### Six #\n",
			[]Block{
				heading(1, "# One"), heading(2, "## Two"), heading(3, "### Three"),
				heading(4, "#### Four"), heading(5, "##### Five"), heading(6, "###### Six #"),
			},
		},
		{"empty ATX heading", "#\n", []Block{heading(1, "#")}},
		{
			"setext h1 and h2",
			"Title\n=====\n\nSub title\non two lines\n---\n",
			[]Block{heading(1, "Title\n====="), heading(2, "Sub title\non two lines\n---")},
		},
		{"rules", "***\n\n---\n\n___\n", []Block{top(Rule, "***"), top(Rule, "---"), top(Rule, "___")}},
		{"fenced code with a language", "```go linenos\nx := 1\n```\n", []Block{code("go", "```go linenos\nx := 1\n```")}},
		{"fenced code without a language", "```\nplain\n```\n", []Block{code("", "```\nplain\n```")}},
		{"tilde fence", "~~~ python\nprint()\n\n~~~\n", []Block{code("python", "~~~ python\nprint()\n\n~~~")}},
		{"unclosed fence at the end", "Text\n\n```sh\necho hi\n\n\n", []Block{top(Paragraph, "Text"), code("sh", "```sh\necho hi")}},
		{"indented code", "    a := 1\n\n    b := 2\n\nafter\n", []Block{code("", "    a := 1\n\n    b := 2"), top(Paragraph, "after")}},
		{"tab-indented code", "\tcode\n", []Block{code("", "\tcode")}},
		{
			"quote with a list inside is one block",
			"> intro\n> - one\n>   - two\n\n> second quote\n",
			[]Block{top(Quote, "> intro\n> - one\n>   - two"), top(Quote, "> second quote")},
		},
		{
			"bullet, ordered and task items",
			"- one\n* two\n\n1. three\n2) four\n\n- [ ] open\n- [x] done\n+ [X] Done\n\n1. [x] ordered task\n",
			[]Block{
				item(Bullet, "- one"), item(Bullet, "* two"),
				item(Ordered, "1. three"), item(Ordered, "2) four"),
				task(false, "- [ ] open"), task(true, "- [x] done"), task(true, "+ [X] Done"),
				task(true, "1. [x] ordered task"),
			},
		},
		// goldmark takes a box with nothing after it as a task too.
		{"brackets that aren't a task box", "- [y] no\n- [ ]\n", []Block{item(Bullet, "- [y] no"), task(false, "- [ ]")}},
		{"image", "![A chart](chart.png)\n", []Block{top(Image, "![A chart](chart.png)")}},
		{"linked image", "[![A chart](chart.png)](https://example.com)\n", []Block{top(Image, "[![A chart](chart.png)](https://example.com)")}},
		{"image with text is a paragraph", "See ![A chart](chart.png) here\n", []Block{top(Paragraph, "See ![A chart](chart.png) here")}},
		{"two images are a paragraph", "![a](a.png)![b](b.png)\n", []Block{top(Paragraph, "![a](a.png)![b](b.png)")}},
		{"HTML block", "<div>\n<p>hi</p>\n</div>\n\nafter\n", []Block{top(Raw, "<div>\n<p>hi</p>\n</div>"), top(Paragraph, "after")}},
		{
			"link reference definitions",
			"[ref]: https://example.com \"Title\"\n[other]: https://example.org\nUse [ref].\n",
			[]Block{top(Raw, "[ref]: https://example.com \"Title\""), top(Raw, "[other]: https://example.org"), top(Paragraph, "Use [ref].")},
		},
		{
			"front matter",
			"---\ntitle: Notes\ntags: [a, b]\n---\n# Notes\n",
			[]Block{top(Raw, "---\ntitle: Notes\ntags: [a, b]\n---"), heading(1, "# Notes")},
		},
		{
			"front matter closed with dots, then a rule",
			"---\nkey: value\n...\n\n---\n",
			[]Block{top(Raw, "---\nkey: value\n..."), top(Rule, "---")},
		},
		{"a rule without a closing line isn't front matter", "---\n\ntext\n", []Block{top(Rule, "---"), top(Paragraph, "text")}},
		{
			"a blank line after the opening line makes it a rule",
			"---\n\nIntro text.\n\n---\n",
			[]Block{top(Rule, "---"), top(Paragraph, "Intro text."), top(Rule, "---")},
		},
		{
			// Without front matter, these lines would be a rule and a setext heading.
			"the closing line closes front matter where it would underline a setext heading",
			"---\nTitle\n---\n\nBody\n",
			[]Block{top(Raw, "---\nTitle\n---"), top(Paragraph, "Body")},
		},
		{"table without body rows", "| a | b |\n|---|:-:|\n", []Block{top(Table, "| a | b |\n|---|:-:|")}},
		{
			"table with three body rows",
			"| a | b |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n5 | 6\n\nafter\n",
			[]Block{
				top(Table, "| a | b |\n|---|---|"),
				child(TableRow, "| 1 | 2 |", 0, 1, ""), child(TableRow, "| 3 | 4 |", 0, 1, ""), child(TableRow, "5 | 6", 0, 1, ""),
				top(Paragraph, "after"),
			},
		},
		{
			// goldmark splits them: the paragraph keeps the lines before the header row.
			"table right after a paragraph",
			"Intro line\n| a |\n| - |\n| 1 |\n",
			[]Block{top(Paragraph, "Intro line"), top(Table, "| a |\n| - |"), child(TableRow, "| 1 |", 1, 1, "")},
		},
		{"indented table rows stay verbatim", "  | a |\n  |---|\n  | 1 |\n", []Block{top(Table, "  | a |\n  |---|"), child(TableRow, "  | 1 |", 0, 1, "")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Split(tt.src)
			assertBlocks(t, withoutSeparators(d.Blocks), tt.want)
			assertPartition(t, tt.src, d)
		})
	}
}

func TestSplitNesting(t *testing.T) {
	deep := func(levels int) string {
		var b strings.Builder
		for i := 0; i < levels; i++ {
			b.WriteString(strings.Repeat("  ", i) + "- level " + string(rune('0'+i)) + "\n")
		}
		return b.String()
	}
	deepWant := func() []Block {
		want := []Block{item(Bullet, "- level 0")}
		for i := 1; i < 8; i++ {
			want = append(want, nested(Bullet, "- level "+string(rune('0'+i)), i-1, i, "  "))
		}
		want[7].Markdown = "- level 7\n  - level 8"
		return want
	}

	tests := []struct {
		name string
		src  string
		want []Block
	}{
		{
			"tight, three deep",
			"- a\n  - b\n    - c\n- d\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "- b", 0, 1, "  "), nested(Bullet, "- c", 1, 2, "  "), item(Bullet, "- d")},
		},
		{
			"loose, three deep",
			"- a\n\n  - b\n\n    - c\n\n- d\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "- b", 0, 1, "  "), nested(Bullet, "- c", 1, 2, "  "), item(Bullet, "- d")},
		},
		{
			"nested item text is relative to its parent",
			"- a\n\n  more of a\n\n  - b\n\n    more of b\n  - c\n",
			[]Block{item(Bullet, "- a\n\n  more of a"), nested(Bullet, "- b\n\n  more of b", 0, 1, "  "), nested(Bullet, "- c", 0, 1, "  ")},
		},
		{
			"ordered parent",
			"1. a\n   - b\n     1. c\n",
			[]Block{item(Ordered, "1. a"), nested(Bullet, "- b", 0, 1, "   "), nested(Ordered, "1. c", 1, 2, "  ")},
		},
		{
			"wide ordered marker",
			"10. a\n    - b\n",
			[]Block{item(Ordered, "10. a"), nested(Bullet, "- b", 0, 1, "    ")},
		},
		{
			"tab-indented children",
			"- a\n\t- b\n\t  more of b\n\t\t- c\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "- b\n  more of b", 0, 1, "\t"), nested(Bullet, "- c", 1, 2, "\t")},
		},
		{
			// goldmark's position of this item is on the next line; Split corrects it.
			"empty nested item indented with a tab",
			"*\n\t*\n0\n",
			[]Block{item(Bullet, "*"), nested(Bullet, "*", 0, 1, "\t"), top(Paragraph, "0")},
		},
		{
			// An empty item can't interrupt a paragraph, so blank lines come first.
			"empty nested items after a tab, between siblings",
			"- a\n\n\t-\n\t- b\n\n\t\t1.\n- c\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "-", 0, 1, "\t"), nested(Bullet, "- b", 0, 1, "\t"), nested(Ordered, "1.", 2, 2, "\t"), item(Bullet, "- c")},
		},
		{
			"nested task items",
			"- [ ] a\n  - [x] b\n",
			[]Block{task(false, "- [ ] a"), func() Block { b := nested(Task, "- [x] b", 0, 1, "  "); b.Checked = true; return b }()},
		},
		{
			"nested lists with different markers are all children",
			"- a\n  - b\n  1. c\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "- b", 0, 1, "  "), nested(Ordered, "1. c", 0, 1, "  ")},
		},
		{
			"an item without text with a child",
			"-\n  - x\n",
			[]Block{item(Bullet, "-"), nested(Bullet, "- x", 0, 1, "  ")},
		},
		{
			"code in an item before its nested list stays in the item",
			"- a\n  ```\n  code\n\n  ```\n  - b\n",
			[]Block{item(Bullet, "- a\n  ```\n  code\n\n  ```"), nested(Bullet, "- b", 0, 1, "  ")},
		},
		{
			"top-level item indented by a space",
			" - a\n   - b\n",
			[]Block{item(Bullet, " - a"), nested(Bullet, "- b", 0, 1, "   ")},
		},
		{
			"fallback: the item continues after its nested list",
			"- a\n  - b\n\n  after the list\n- c\n",
			[]Block{item(Bullet, "- a\n  - b\n\n  after the list"), item(Bullet, "- c")},
		},
		{
			"fallback only for the item that continues",
			"- a\n  - b\n    - c\n\n    after c's list\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "- b\n  - c\n\n  after c's list", 0, 1, "  ")},
		},
		{
			"fallback: the nested list starts on the item's first line",
			"- - a\n  - b\n- c\n",
			[]Block{item(Bullet, "- - a\n  - b"), item(Bullet, "- c")},
		},
		{"fallback: the 9th level stays in the 8th", deep(9), deepWant()},
		{
			"a list inside a quote isn't split",
			"> - a\n>   - b\n",
			[]Block{top(Quote, "> - a\n>   - b")},
		},
		{
			"a table inside an item stays in the item",
			"- a\n\n  | x |\n  |---|\n  | 1 |\n",
			[]Block{item(Bullet, "- a\n\n  | x |\n  |---|\n  | 1 |")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Split(tt.src)
			assertBlocks(t, withoutSeparators(d.Blocks), tt.want)
			assertPartition(t, tt.src, d)
			if got := Join(d); got != tt.src {
				t.Errorf("Join(Split(s)):\n got  %q\n want %q", got, tt.src)
			}
		})
	}
}

func TestSplitSeparators(t *testing.T) {
	d := Split("\n\n# Title\n  \n\n- a\n\n  - b\n \n- c\n\n\n")
	if d.Lead != "\n\n" {
		t.Errorf("Lead = %q, want two newlines", d.Lead)
	}
	want := []string{"\n  \n\n", "\n\n", "\n \n", "\n\n\n"}
	if len(d.Blocks) != len(want) {
		t.Fatalf("got %d blocks, want %d:\n%s", len(d.Blocks), len(want), describe(d.Blocks))
	}
	for i, w := range want {
		if d.Blocks[i].Separator != w {
			t.Errorf("block %d separator = %q, want %q", i, d.Blocks[i].Separator, w)
		}
	}
}
