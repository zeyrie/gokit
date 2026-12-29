package mdblock

// Kind is what a block is.
type Kind string

// The kinds of block that Split produces.
const (
	// Paragraph is a paragraph of text.
	Paragraph Kind = "paragraph"
	// Heading is an ATX (#) or setext (underlined) heading; Block.Level says which level.
	Heading Kind = "heading"
	// ListItem is one item of a bullet, ordered or task list; Block.List says which.
	ListItem Kind = "list_item"
	// Table is a table's header row and delimiter row; its body rows are its TableRow children.
	Table Kind = "table"
	// TableRow is one body row of a table; always a child of a Table.
	TableRow Kind = "table_row"
	// Code is a fenced or indented code block; Block.Language has a fenced block's language.
	Code Kind = "code"
	// Quote is a block quote with everything in it: nothing inside a quote is split.
	Quote Kind = "quote"
	// Rule is a thematic break (---, ***, ___).
	Rule Kind = "rule"
	// Image is a paragraph that is only one image, optionally inside a link.
	Image Kind = "image"
	// Raw is anything else, verbatim: HTML blocks, link reference definitions, front matter, …
	Raw Kind = "raw"
)

// ListKind is the kind of list a ListItem is in.
type ListKind string

// The kinds of list.
const (
	// Bullet is an item of a list with -, + or * markers.
	Bullet ListKind = "bullet"
	// Ordered is an item of a list with 1. or 1) markers.
	Ordered ListKind = "ordered"
	// Task is a bullet or ordered item whose text starts with [ ] or [x].
	Task ListKind = "task"
)

// Block is one block of a document.
type Block struct {
	// Kind is what the block is.
	Kind Kind
	// Markdown is the block's own text, relative to its parent: the indentation that its position in the parent
	// adds is removed from each line that isn't whitespace only. It has no trailing newline; a line ending in \r\n
	// keeps its \r.
	Markdown string
	// Indent is, for nested blocks, what the parent's position adds before each line, relative to the parent;
	// "" at depth 0 and for table rows.
	Indent string
	// Separator is the exact text after the block up to the next block in document order (or the end of the
	// document), starting with the newline that ends the block's last line. It is whitespace only.
	Separator string
	// Parent is the index of the parent block in the same slice, or -1.
	Parent int
	// Depth is 0 for top-level blocks, and one more than the parent's for nested ones.
	Depth int
	// Level is a heading's level, 1–6; 0 for other kinds.
	Level int
	// List is the kind of list a ListItem is in; "" for other kinds.
	List ListKind
	// Checked says whether a Task item is ticked.
	Checked bool
	// Language is the first word of a fenced code block's info string; "" otherwise.
	Language string
}

// Doc is a document as blocks.
type Doc struct {
	// Lead is the blank lines before the first block (whitespace only). A whitespace-only document has no blocks
	// and is all Lead.
	Lead string
	// Blocks are the document's blocks in document order; a block's children follow it directly, before its next
	// sibling.
	Blocks []Block
}
