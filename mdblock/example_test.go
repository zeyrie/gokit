package mdblock_test

import (
	"fmt"
	"strings"

	"github.com/zeyrie/gokit/mdblock"
)

func Example() {
	src := "# Plan\n\n- design\n  - review it\n- build\n"
	doc := mdblock.Split(src)

	// Edit one block: its Markdown is relative to its parent, so indentation takes care of itself.
	doc.Blocks[2].Markdown = "- review it twice"
	fmt.Print(mdblock.Join(doc))
	// Output:
	// # Plan
	//
	// - design
	//   - review it twice
	// - build
}

func ExampleSplit() {
	src := `# Release

- Ship it
  - Tell the team
- Celebrate

| Step | Owner |
|------|-------|
| Tag  | Sam   |
`
	for _, b := range mdblock.Split(src).Blocks {
		fmt.Printf("%-9s depth %d  %q\n", b.Kind, b.Depth, b.Markdown)
	}
	// Output:
	// heading   depth 0  "# Release"
	// list_item depth 0  "- Ship it"
	// list_item depth 1  "- Tell the team"
	// list_item depth 0  "- Celebrate"
	// table     depth 0  "| Step | Owner |\n|------|-------|"
	// table_row depth 1  "| Tag  | Sam   |"
}

func ExampleJoin() {
	src := "Title\r\n=====\r\n\r\n\r\n* item   \r\n    * nested\r\n\r\nno final newline"
	fmt.Println(mdblock.Join(mdblock.Split(src)) == src)
	// Output: true
}

func ExampleMatch() {
	old := mdblock.Split("# Notes\n\nFirst point.\n\nSecond point.\n").Blocks
	edited := mdblock.Split("# Notes\n\nA new point.\n\nFirst point.\n\nSecond point, reworded.\n").Blocks

	for i, p := range mdblock.Match(old, edited) {
		switch {
		case p.Old < 0:
			fmt.Printf("%q is new\n", edited[i].Markdown)
		case p.Changed:
			fmt.Printf("%q keeps block %d, changed\n", edited[i].Markdown, p.Old)
		default:
			fmt.Printf("%q keeps block %d\n", edited[i].Markdown, p.Old)
		}
	}
	// Output:
	// "# Notes" keeps block 0
	// "A new point." is new
	// "First point." keeps block 1
	// "Second point, reworded." keeps block 2, changed
}

func ExampleHeadingText() {
	fmt.Println(mdblock.HeadingText("## Getting *started* ##"))
	fmt.Println(mdblock.HeadingText("Setext title\n============"))
	// Output:
	// Getting *started*
	// Setext title
}

func ExampleChildIndent() {
	item := mdblock.Split("10. Prepare\n").Blocks[0]
	fmt.Printf("%q\n", mdblock.ChildIndent(item))
	fmt.Print(strings.Join([]string{item.Markdown, mdblock.ChildIndent(item) + "- first step"}, "\n") + "\n")
	// Output:
	// "    "
	// 10. Prepare
	//     - first step
}
