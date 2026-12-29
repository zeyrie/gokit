package mdblock

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestJoinException(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{
			"a lazy continuation line comes back indented",
			"- a\n  - b\nlazy line\n",
			"- a\n  - b\n  lazy line\n",
		},
		{
			"a line with less indentation than its item comes back indented",
			"- a\n    - b\n  continued\n",
			"- a\n    - b\n    continued\n",
		},
		{
			"a tab instead of spaces comes back as the first line's spaces",
			"- a\n  - b\n\tcontinued\n",
			"- a\n  - b\n    continued\n",
		},
		{
			"a nested item indented with spaces under a tab-indented parent",
			"- a\n\t- b\n      - c\n",
			"- a\n\t- b\n\t  - c\n",
		},
		{
			"spaces on a blank line inside a nested block are dropped",
			"- a\n  - b\n   \n    more of b\n",
			"- a\n  - b\n\n    more of b\n",
		},
		{
			"a carriage return on a blank line inside a nested block stays",
			"- a\r\n  - b\r\n   \r\n    more of b\r\n",
			"- a\r\n  - b\r\n\r\n    more of b\r\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first := Split(tt.src)
			got := Join(first)
			if got != tt.want {
				t.Fatalf("Join(Split(s)):\n got  %q\n want %q", got, tt.want)
			}
			if again := Split(got); !reflect.DeepEqual(again, first) {
				t.Errorf("Split of the normalised text differs:\n got\n%s want\n%s", describe(again.Blocks), describe(first.Blocks))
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

// FuzzSplitJoin checks the round trip on any input: Split of the joined text gives the same blocks, and the Lead
// and separators are whitespace only.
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
		joined := Join(first)
		// The exception only changes spaces and tabs at the start of lines inside nested blocks.
		if noIndent(joined) != noIndent(src) {
			t.Fatalf("Join(Split(s)) differs in more than spaces and tabs\nsource: %q\njoined: %q", src, joined)
		}
		if again := Split(joined); !reflect.DeepEqual(again, first) {
			t.Fatalf("Split(Join(Split(s))) differs\nsource: %q\njoined: %q\nfirst:\n%s again:\n%s", src, joined, describe(first.Blocks), describe(again.Blocks))
		}
	})
}

// noIndent is s without the spaces and tabs at the start of each line.
func noIndent(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimLeft(l, " \t")
	}
	return strings.Join(lines, "\n")
}
