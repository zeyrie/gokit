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
//     ("- - a"), or below the 8th level.
//   - A Table block holds the header and delimiter rows; each body row is a TableRow child.
//
// A nested block's Markdown is relative to its parent: the indentation that its place in the parent adds (its
// Indent, on top of its parent's) is removed from each of its lines.
//
// Front matter is a document whose first line is exactly --- and that has a later line exactly --- or ...: those
// lines are one Raw block. (A document that starts with a thematic break and has another one later is read as
// front matter too.)
//
// # The byte-for-byte rule
//
// Blocks cover whole lines. Each block's Separator holds the exact whitespace after it, up to the next block, and
// the Doc's Lead holds the blank lines before the first one; no other text is ever left out of a block. So
// Join(Split(s)) == s for every s, \r\n line endings, trailing spaces and a missing final newline included, with one
// exception: whitespace that only nests, inside nested blocks, comes back normalised.
//
//   - Lazy continuation lines of a nested item (with less indentation than the item) come back indented.
//   - A line indented with other whitespace than the item's first line (tabs instead of spaces) comes back with the
//     first line's indentation.
//   - Spaces on blank lines inside a nested block are dropped (a \r stays).
//
// Each of these renders the same, and Split of the result gives the same blocks.
package mdblock
