package mdblock

import (
	"fmt"
	"strings"
	"testing"
)

// top builds an expected top-level block; the other builders below set the fields of their kind.
func top(kind Kind, md string) Block { return Block{Kind: kind, Markdown: md, Parent: -1} }

func child(kind Kind, md string, parent, depth int, indent string) Block {
	return Block{Kind: kind, Markdown: md, Parent: parent, Depth: depth, Indent: indent}
}

func heading(level int, md string) Block {
	b := top(Heading, md)
	b.Level = level
	return b
}

func code(lang, md string) Block {
	b := top(Code, md)
	b.Language = lang
	return b
}

func item(list ListKind, md string) Block {
	b := top(ListItem, md)
	b.List = list
	return b
}

func nested(list ListKind, md string, parent, depth int, indent string) Block {
	b := child(ListItem, md, parent, depth, indent)
	b.List = list
	return b
}

func task(checked bool, md string) Block {
	b := item(Task, md)
	b.Checked = checked
	return b
}

// withoutSeparators is a copy of blocks with empty separators, for comparing structure only.
func withoutSeparators(blocks []Block) []Block {
	out := make([]Block, len(blocks))
	for i, b := range blocks {
		b.Separator = ""
		out[i] = b
	}
	return out
}

// assertBlocks compares blocks field by field and reports every difference.
func assertBlocks(t *testing.T, got, want []Block) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("got %d blocks, want %d:\n%s", len(got), len(want), describe(got))
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("block %d:\n got  %+v\n want %+v", i, got[i], want[i])
		}
	}
}

func describe(blocks []Block) string {
	var b strings.Builder
	for i, blk := range blocks {
		fmt.Fprintf(&b, "%2d %+v\n", i, blk)
	}
	return b.String()
}

// assertPartition checks that the Lead, the blocks' absolute text and the separators are the source, that the
// Lead and separators are whitespace only, that no block is empty, and that the tree is consistent.
func assertPartition(t *testing.T, src string, d Doc) {
	t.Helper()
	if !isBlank(d.Lead) {
		t.Errorf("Lead %q isn't whitespace only", d.Lead)
	}
	if len(d.Blocks) == 0 && d.Lead != src {
		t.Errorf("no blocks, but Lead %q isn't the source %q", d.Lead, src)
	}
	abs := make([]string, len(d.Blocks))
	var rebuilt strings.Builder
	rebuilt.WriteString(d.Lead)
	for i, b := range d.Blocks {
		if b.Markdown == "" {
			t.Errorf("block %d has no Markdown", i)
		}
		if !isBlank(b.Separator) {
			t.Errorf("block %d: separator %q isn't whitespace only", i, b.Separator)
		}
		if i+1 < len(d.Blocks) && !strings.Contains(b.Separator, "\n") {
			t.Errorf("block %d: separator %q has no newline before the next block", i, b.Separator)
		}
		switch {
		case b.Parent == -1:
			if b.Depth != 0 || b.Indent != "" {
				t.Errorf("block %d: top-level block with depth %d, indent %q", i, b.Depth, b.Indent)
			}
		case b.Parent < 0 || b.Parent >= i:
			t.Errorf("block %d: parent %d isn't an earlier block", i, b.Parent)
		default:
			if b.Depth != d.Blocks[b.Parent].Depth+1 {
				t.Errorf("block %d: depth %d under a parent at depth %d", i, b.Depth, d.Blocks[b.Parent].Depth)
			}
			abs[i] = abs[b.Parent]
		}
		abs[i] += b.Indent
		writeIndented(&rebuilt, b.Markdown, abs[i])
		rebuilt.WriteString(b.Separator)
	}
	for i, b := range d.Blocks {
		// Children follow their parent directly: every block between a block and its parent is a descendant of
		// that parent.
		for j := i - 1; j > b.Parent && b.Parent >= 0; j-- {
			if d.Blocks[j].Depth <= b.Depth-1 {
				t.Errorf("block %d isn't right after its parent's subtree", i)
				break
			}
		}
	}
	if got := rebuilt.String(); got != src {
		t.Errorf("the partition isn't the source:\n got  %q\n want %q", got, src)
	}
}
