// Package mdblock splits Markdown into blocks and joins them back byte for byte.
//
// It is for storing a document as an ordered list of blocks, each holding verbatim Markdown, so that different
// blocks can be edited at once and each can carry an identity and a version of its own. Split turns a text into a
// Doc, Join turns it back, Match pairs the blocks of an edited document with the old ones so that unchanged blocks
// keep their identity, and HeadingText and ChildIndent help with headings and new list items.
//
// # Blocks
//
// Markdown is parsed as CommonMark with the GitHub extensions (tables, task lists, strikethrough, autolinks), using
// goldmark. Each top-level element is a block: a Paragraph, Heading, Code block, Quote (with everything in it),
// Rule, Image (a paragraph that is only one image, possibly linked) or Raw (HTML blocks, link reference
// definitions, front matter and anything else). Two elements nest:
//
//   - Lists have no block of their own: each item is a ListItem block, and the items of a list nested in an item
//     are that item's children, up to 8 levels deep. An item keeps its nested lists in its own text instead when
//     something other than a list follows them in the item, when the nested list starts on the item's first line
//     ("- - a"), below the 8th level, or when a line in them doesn't start with its block's indentation (a lazy
//     continuation line, or tabs where the item's first line has spaces).
//   - A Table block holds the header and delimiter rows; each body row is a TableRow child.
//
// A nested block's Markdown is relative to its parent: the indentation that its place in the parent adds (its
// Indent, on top of its parent's) is removed from each of its lines; whitespace-only lines stay as they are.
//
// Front matter is a document whose first line is exactly ---, whose second line isn't blank, and that has a later
// line exactly --- or ...: those lines, through the first such later line, are one Raw block. That closing line
// closes it even where Markdown would read it as a setext underline or a rule. (So a document that starts with a
// thematic break directly followed by text, and has another such line later, is read as front matter too; with a
// blank line after the opening ---, it is a rule.)
//
// A block's text is a slice of the document, and is parsed in it. Where no blank line separates two blocks (text
// right after a link reference definition, a table right after a paragraph), a block's Markdown may parse
// differently when read on its own than it does in place. Join is exact all the same.
//
// # The byte-for-byte rule
//
// Blocks cover whole lines. Each block's Separator holds the exact whitespace after it, up to the next block, and
// the Doc's Lead holds the blank lines before the first one; no other text is ever left out of a block. A nested
// block is split off only when each of its lines starts with its indentation, so that Join can put it back. So
// Join(Split(s)) == s for every s, \r\n line endings, tabs, trailing spaces, whitespace-only lines and a missing
// final newline included.
package mdblock
