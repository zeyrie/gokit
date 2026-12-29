package mdblock

import (
	"os"
	"path/filepath"
	"testing"
)

// corpus reads every file of testdata/corpus.
func corpus(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("testdata", "corpus", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) < 12 {
		t.Fatalf("the corpus has %d files, want at least 12", len(paths))
	}
	files := make(map[string]string, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.Base(p)] = string(b)
	}
	return files
}

func TestJoinIsExact(t *testing.T) {
	for name, src := range corpus(t) {
		t.Run(name, func(t *testing.T) {
			if got := Join(Split(src)); got != src {
				t.Errorf("Join(Split(s)) differs:\n got  %q\n want %q", got, src)
			}
		})
	}

	tests := []struct {
		name string
		src  string
	}{
		{"empty", ""},
		{"only blank lines", "\n\n\n"},
		{"only whitespace", " \t\n  \r\n\t"},
		{"no final newline", "# Title\n\npara"},
		{"no final newline after a nested item", "- a\n  - b"},
		{"no final newline after a table row", "| a |\n|---|\n| 1 |"},
		{"CRLF everywhere", "# Title\r\n\r\n- a\r\n  - b\r\n\r\n    more\r\n\r\n| a |\r\n|---|\r\n| 1 |\r\n"},
		{"CRLF and no final newline", "para\r\n\r\n- a\r\n  - b\r"},
		{"three blank lines between blocks", "one\n\n\n\ntwo\n\n\n\n- a\n\n\n\n  - b\n"},
		{"leading blank lines", "\n\n\n# Title\n"},
		{"leading whitespace lines", " \n\t\n# Title\n"},
		{"trailing spaces on lines", "para   \nline two\t\n\n- a  \n  - b   \n    more  \n"},
		{"spaces on blank lines between top-level blocks", "one\n   \n\t\ntwo\n  \n"},
		{"spaces on blank lines between nested items", "- a\n  \n  - b\n    \n  - c\n \t \n- d\n"},
		{"single space document", " "},
		{"one character", "x"},
		{"blank line with a carriage return only", "a\n\r\nb\n"},
		{"lone carriage returns inside a line", "a\rb\n\n- c\r d\n  - e\r f\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Join(Split(tt.src)); got != tt.src {
				t.Errorf("Join(Split(s)) differs:\n got  %q\n want %q", got, tt.src)
			}
		})
	}
}

// TestSplitUnevenIndentation checks that a sub-list with a line that doesn't start with its block's indentation
// stays in its item's text, so that the text still joins back byte for byte.
func TestSplitUnevenIndentation(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []Block
	}{
		{
			"a lazy continuation line",
			"- a\n  - b\nlazy line\n- c\n",
			[]Block{item(Bullet, "- a\n  - b\nlazy line"), item(Bullet, "- c")},
		},
		{
			"a line with less indentation than its item",
			"- a\n    - b\n  continued\n",
			[]Block{item(Bullet, "- a\n    - b\n  continued")},
		},
		{
			"a tab where the item has spaces",
			"- a\n  - b\n\tcontinued\n",
			[]Block{item(Bullet, "- a\n  - b\n\tcontinued")},
		},
		{
			"spaces where the parent has a tab",
			"- a\n\t- b\n      - c\n",
			[]Block{item(Bullet, "- a\n\t- b\n      - c")},
		},
		{
			"only the item whose sub-list has the line keeps it",
			"- a\n  - b\n    - c\n  lazy for c\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "- b\n  - c\nlazy for c", 0, 1, "  ")},
		},
		{
			"a lazy line of a top-level item is no problem",
			"- a\nlazy\n  - b\n",
			[]Block{item(Bullet, "- a\nlazy"), nested(Bullet, "- b", 0, 1, "  ")},
		},
		{
			"a lazy line that would be a heading if it were indented",
			"*\n\t * 0\n0\n\t\t * 0\n0\n\t  # 00000",
			[]Block{item(Bullet, "*\n\t * 0\n0\n\t\t * 0\n0\n\t  # 00000")},
		},
		{
			"whitespace-only lines inside a nested block stay as they are",
			"- a\n  - b\n   \n    more of b\n\t\n    and more\n",
			[]Block{item(Bullet, "- a"), nested(Bullet, "- b\n   \n  more of b\n\t\n  and more", 0, 1, "  ")},
		},
		{
			"whitespace-only lines with CRLF",
			"- a\r\n  - b\r\n   \r\n    more of b\r\n",
			[]Block{item(Bullet, "- a\r"), nested(Bullet, "- b\r\n   \r\n  more of b\r", 0, 1, "  ")},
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

func TestPartition(t *testing.T) {
	for name, src := range corpus(t) {
		t.Run(name, func(t *testing.T) {
			assertPartition(t, src, Split(src))
		})
	}
}

func TestSplitWhitespaceOnly(t *testing.T) {
	for _, src := range []string{"", "\n", "  \n\t\n", "\r\n\r\n"} {
		d := Split(src)
		if d.Lead != src || len(d.Blocks) != 0 {
			t.Errorf("Split(%q) = %+v, want everything in Lead", src, d)
		}
	}
}

// FuzzSplitJoin checks the round trip on any input: Join gives the text back, and the Lead and separators are
// whitespace only.
func FuzzSplitJoin(f *testing.F) {
	for _, src := range []string{"", "# a\n\n- b\n  - c\n", "| a |\n|---|\n| 1 |", "---\nx: 1\n---\n", "- a\n\t- b\nlazy\n", "> q\n\n    code\r\n"} {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		first := Split(src)
		if !isBlank(first.Lead) {
			t.Fatalf("Lead %q isn't whitespace only", first.Lead)
		}
		for i, b := range first.Blocks {
			if !isBlank(b.Separator) || b.Markdown == "" {
				t.Fatalf("block %d: Markdown %q, separator %q", i, b.Markdown, b.Separator)
			}
		}
		if joined := Join(first); joined != src {
			t.Fatalf("Join(Split(s)) differs\nsource: %q\njoined: %q\nblocks:\n%s", src, joined, describe(first.Blocks))
		}
	})
}
