package mdblock

import (
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// maxDepth is how many levels of list items nest as blocks; lists below the deepest level stay in their item's text.
const maxDepth = 8

// Split splits a Markdown text into blocks. It never fails: every text is Markdown.
//
// Blocks, their separators and the Doc's Lead are slices of the text, so Join gives the text back byte for byte,
// except whitespace that only nests (see the package documentation).
func Split(markdown string) Doc {
	s := newSplitter(markdown)
	s.siblings(s.topEntries(), len(s.starts), -1, 0)
	return s.doc()
}

// splitter holds the state of one Split.
type splitter struct {
	src    string
	starts []int  // the offset where each line starts; a line ends after its \n
	parsed []byte // what goldmark parsed: the source after any front matter
	off    int    // the offset of parsed in src

	blocks []Block
	spans  [][2]int // each block's own lines, [first, end)
	abs    []string // each block's absolute indentation: abs(parent) + Indent
}

// entry is a block to place: a node, or a raw run of lines when node is nil.
type entry struct {
	node  ast.Node
	start int // the line it starts on
	col   int // list items: the column their list starts at (their parent item's content column, or 0)
}

func newSplitter(src string) *splitter {
	s := &splitter{src: src}
	for i := 0; i < len(src); {
		s.starts = append(s.starts, i)
		j := strings.IndexByte(src[i:], '\n')
		if j < 0 {
			break
		}
		i += j + 1
	}
	return s
}

// lineStart is the offset of line i; one past the last line is the end of the text.
func (s *splitter) lineStart(i int) int {
	if i >= len(s.starts) {
		return len(s.src)
	}
	return s.starts[i]
}

// line is line i without its \n (a \r stays).
func (s *splitter) line(i int) string {
	return strings.TrimSuffix(s.src[s.lineStart(i):s.lineStart(i+1)], "\n")
}

func (s *splitter) blank(i int) bool {
	return isBlank(s.line(i))
}

// lineOf is the line that contains offset off.
func (s *splitter) lineOf(off int) int {
	return sort.Search(len(s.starts), func(i int) bool { return s.starts[i] > off }) - 1
}

// contentEnd is where the text of lines before end stops: before the \n that ends line end-1, if it has one.
func (s *splitter) contentEnd(end int) int {
	e := s.lineStart(end)
	if e > 0 && s.src[e-1] == '\n' {
		e--
	}
	return e
}

// trim drops blank lines from the end of [start, end), keeping at least the first line.
func (s *splitter) trim(start, end int) int {
	for end > start+1 && s.blank(end-1) {
		end--
	}
	return end
}

// topEntries are the top-level blocks to place: front matter, raw runs before the first node, then the parsed
// nodes, with each list replaced by its items.
func (s *splitter) topEntries() []entry {
	var es []entry
	from := s.frontMatterEnd()
	if from > 0 {
		es = append(es, entry{start: 0})
	}
	s.off = s.lineStart(from)
	s.parsed = []byte(s.src[s.off:])
	md := goldmark.New(goldmark.WithExtensions(extension.GFM))
	doc := md.Parser().Parse(text.NewReader(s.parsed))

	var nodes []entry
	for c := doc.FirstChild(); c != nil; c = c.NextSibling() {
		if l, ok := c.(*ast.List); ok {
			nodes = s.appendItems(nodes, l)
			continue
		}
		nodes = s.appendEntry(nodes, c)
	}

	firstNode := len(s.starts)
	if len(nodes) > 0 {
		firstNode = nodes[0].start
	}
	for i := from; i < firstNode; i++ {
		if !s.blank(i) && (i == from || s.blank(i-1)) {
			es = append(es, entry{start: i})
		}
	}
	return append(es, nodes...)
}

// appendEntry adds a node that starts after the previous entry; a node that can't be placed, or that starts on the
// previous entry's line, stays in the previous entry's text.
func (s *splitter) appendEntry(es []entry, n ast.Node) []entry {
	start, ok := s.startLine(n)
	if !ok || (len(es) > 0 && start <= es[len(es)-1].start) {
		return es
	}
	return append(es, entry{node: n, start: start})
}

func (s *splitter) appendItems(es []entry, l *ast.List) []entry {
	for it := l.FirstChild(); it != nil; it = it.NextSibling() {
		es = s.appendEntry(es, it)
	}
	return es
}

// startLine is the line a node starts on: from its position, or else from the first lines of it or a descendant.
func (s *splitter) startLine(n ast.Node) (int, bool) {
	if p := n.Pos(); p >= 0 {
		return s.lineOf(p + s.off), true
	}
	found := -1
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && c.Type() == ast.TypeBlock && c.Lines().Len() > 0 {
			found = c.Lines().At(0).Start
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	if found < 0 {
		return 0, false
	}
	return s.lineOf(found + s.off), true
}

// siblings places a run of sibling entries; the last one's range ends at to.
func (s *splitter) siblings(es []entry, to, parent, depth int) {
	for i, e := range es {
		end := to
		if i+1 < len(es) {
			end = es[i+1].start
		}
		s.place(e, end, parent, depth)
	}
}

// place adds the blocks of one entry, whose range is [e.start, end) before trimming.
func (s *splitter) place(e entry, end, parent, depth int) {
	switch n := e.node.(type) {
	case nil:
		s.add(Block{Kind: Raw}, e.start, s.trim(e.start, end), parent, depth, false)
	case *ast.ListItem:
		s.placeItem(n, e, end, parent, depth)
	case *east.Table:
		s.placeTable(n, e.start, end, parent, depth)
	default:
		s.add(s.classify(n), e.start, s.trim(e.start, end), parent, depth, false)
	}
}

func (s *splitter) placeItem(n *ast.ListItem, e entry, end, parent, depth int) {
	b := Block{Kind: ListItem}
	b.List, b.Checked = listKind(n)
	if depth+1 < maxDepth {
		if children := s.nestedItems(n, e, end); len(children) > 0 {
			idx := s.add(b, e.start, s.trim(e.start, children[0].start), parent, depth, true)
			s.siblings(children, end, idx, depth+1)
			return
		}
	}
	s.add(b, e.start, s.trim(e.start, end), parent, depth, true)
}

// nestedItems are the items of an item's nested lists, when they can be its children: the item's first nested list
// starts after the item's first line, nothing but lists follows it in the item, and every nested item can be placed
// on a line of its own before end.
func (s *splitter) nestedItems(n *ast.ListItem, e entry, end int) []entry {
	var first ast.Node
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if _, ok := c.(*ast.List); ok {
			first = c
			break
		}
	}
	if first == nil {
		return nil
	}
	col := e.col + n.Offset // the item's content column
	var es []entry
	lo := e.start
	for c := first; c != nil; c = c.NextSibling() {
		l, ok := c.(*ast.List)
		if !ok {
			return nil
		}
		for it := l.FirstChild(); it != nil; it = it.NextSibling() {
			start, ok := s.nestedStart(it, l, col, lo, end)
			if !ok {
				return nil
			}
			es = append(es, entry{node: it, start: start, col: col})
			lo = start
		}
	}
	return es
}

// nestedStart is the line a nested list item starts on, strictly between lines lo and hi. col is the content column
// of the item it is nested in.
//
// goldmark's position of a nested item is off when the item's line has a tab that reaches past col: the parser has
// consumed col columns, keeps the rest of the tab as padding, and counts that padding in the position (up to 3
// bytes, which for an empty item lands on the next line). So the line is the one where removing that line's
// padding from the position lands on the item's marker.
func (s *splitter) nestedStart(it ast.Node, l *ast.List, col, lo, hi int) (int, bool) {
	p := it.Pos()
	if p < 0 {
		start, ok := s.startLine(it)
		return start, ok && start > lo && start < hi
	}
	p += s.off
	for line := s.lineOf(max(s.off, p-3)); line <= s.lineOf(p); line++ {
		r := p - s.padding(line, col)
		if line > lo && line < hi && r >= s.lineStart(line) && r < s.lineStart(line+1) && s.markerAt(r, l) {
			return line, true
		}
	}
	return 0, false
}

// padding is how many columns of a tab in line's leading whitespace reach past column col.
func (s *splitter) padding(line, col int) int {
	text := s.line(line)
	c := 0
	for i := 0; i < len(text) && c < col; i++ {
		switch text[i] {
		case ' ':
			c++
		case '\t':
			next := c + 4 - c%4
			if next > col {
				return next - col
			}
			c = next
		default:
			return 0
		}
	}
	return 0
}

// markerAt says whether offset r is the start of a marker of list l with only whitespace before it on its line.
func (s *splitter) markerAt(r int, l *ast.List) bool {
	for i := r - 1; i >= 0 && s.src[i] != '\n'; i-- {
		if s.src[i] != ' ' && s.src[i] != '\t' {
			return false
		}
	}
	i := r
	if l.IsOrdered() {
		for i < len(s.src) && s.src[i] >= '0' && s.src[i] <= '9' {
			i++
		}
		if i == r {
			return false
		}
	}
	if i >= len(s.src) || s.src[i] != l.Marker {
		return false
	}
	i++
	return i == len(s.src) || strings.IndexByte(" \t\r\n", s.src[i]) >= 0
}

func (s *splitter) placeTable(n *east.Table, start, end, parent, depth int) {
	var rows []entry
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if _, ok := c.(*east.TableRow); ok {
			if l, ok := s.startLine(c); ok && l > start && (len(rows) == 0 || l > rows[len(rows)-1].start) {
				rows = append(rows, entry{node: c, start: l})
			}
		}
	}
	headEnd := end
	if len(rows) > 0 {
		headEnd = rows[0].start
	}
	idx := s.add(Block{Kind: Table}, start, s.trim(start, headEnd), parent, depth, false)
	for i, r := range rows {
		rowEnd := end
		if i+1 < len(rows) {
			rowEnd = rows[i+1].start
		}
		s.add(Block{Kind: TableRow}, r.start, s.trim(r.start, rowEnd), idx, depth+1, false)
	}
}

// classify is the block of a node that has no children as blocks.
func (s *splitter) classify(n ast.Node) Block {
	switch n := n.(type) {
	case *ast.Paragraph:
		if onlyImage(n) {
			return Block{Kind: Image}
		}
		return Block{Kind: Paragraph}
	case *ast.Heading:
		return Block{Kind: Heading, Level: n.Level}
	case *ast.ThematicBreak:
		return Block{Kind: Rule}
	case *ast.FencedCodeBlock:
		b := Block{Kind: Code}
		if n.Info != nil {
			if f := strings.Fields(string(n.Info.Segment.Value(s.parsed))); len(f) > 0 {
				b.Language = f[0]
			}
		}
		return b
	case *ast.CodeBlock:
		return Block{Kind: Code}
	case *ast.Blockquote:
		return Block{Kind: Quote}
	default:
		return Block{Kind: Raw}
	}
}

// onlyImage says whether a paragraph's only inline is one image, or one link whose only child is one image.
func onlyImage(p *ast.Paragraph) bool {
	c := p.FirstChild()
	if c == nil || c.NextSibling() != nil {
		return false
	}
	if l, ok := c.(*ast.Link); ok {
		c = l.FirstChild()
		if c == nil || c.NextSibling() != nil {
			return false
		}
	}
	_, ok := c.(*ast.Image)
	return ok
}

// listKind is the kind of list an item is in, and whether a task item is ticked.
func listKind(n *ast.ListItem) (ListKind, bool) {
	if first := n.FirstChild(); first != nil {
		if box, ok := first.FirstChild().(*east.TaskCheckBox); ok && first.Type() == ast.TypeBlock {
			return Task, box.IsChecked
		}
	}
	if l, ok := n.Parent().(*ast.List); ok && l.IsOrdered() {
		return Ordered, false
	}
	return Bullet, false
}

// add appends a block covering lines [start, end) and returns its index. With indent, the block's Indent is found
// from its first line (nested list items); otherwise it is "" (table rows and top-level blocks).
func (s *splitter) add(b Block, start, end, parent, depth int, indent bool) int {
	absParent := ""
	if parent >= 0 {
		absParent = s.abs[parent]
	}
	if indent && parent >= 0 {
		b.Indent = indentOf(s.line(start), absParent)
	}
	abs := absParent + b.Indent
	b.Markdown = s.text(start, end, abs)
	b.Parent, b.Depth = parent, depth
	s.blocks = append(s.blocks, b)
	s.spans = append(s.spans, [2]int{start, end})
	s.abs = append(s.abs, abs)
	return len(s.blocks) - 1
}

// text is lines [start, end) relative to abs: verbatim when abs is "", else each line without abs.
func (s *splitter) text(start, end int, abs string) string {
	if abs == "" {
		return s.src[s.lineStart(start):s.contentEnd(end)]
	}
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		lines = append(lines, relative(s.line(i), abs))
	}
	return strings.Join(lines, "\n")
}

// doc assembles the result: the Lead and each block's Separator are the text between the blocks' lines.
func (s *splitter) doc() Doc {
	if len(s.blocks) == 0 {
		return Doc{Lead: s.src}
	}
	for i := range s.blocks {
		to := len(s.src)
		if i+1 < len(s.blocks) {
			to = s.lineStart(s.spans[i+1][0])
		}
		s.blocks[i].Separator = s.src[s.contentEnd(s.spans[i][1]):to]
	}
	return Doc{Lead: s.src[:s.lineStart(s.spans[0][0])], Blocks: s.blocks}
}

// frontMatterEnd is the line after a front matter block (first line exactly ---, closed by a later line exactly ---
// or ...), or 0 when the text has none.
func (s *splitter) frontMatterEnd() int {
	if len(s.starts) < 2 || strings.TrimSuffix(s.line(0), "\r") != "---" {
		return 0
	}
	for i := 1; i < len(s.starts); i++ {
		if l := strings.TrimSuffix(s.line(i), "\r"); l == "---" || l == "..." {
			return i + 1
		}
	}
	return 0
}

// indentOf is what a nested block's first line adds to its parent's indentation: its leading whitespace without
// absParent, or, when the line doesn't start with absParent, the extra columns as spaces.
func indentOf(first, absParent string) string {
	lead := first[:len(first)-len(strings.TrimLeft(first, " \t"))]
	if strings.HasPrefix(lead, absParent) {
		return lead[len(absParent):]
	}
	return strings.Repeat(" ", max(0, columns(lead)-columns(absParent)))
}

// relative is a line of a nested block without its indentation abs: blank lines become empty (keeping a \r),
// lines that start with abs lose it, others lose leading whitespace up to abs's width.
func relative(line, abs string) string {
	if isBlank(line) {
		if strings.HasSuffix(line, "\r") {
			return "\r"
		}
		return ""
	}
	if strings.HasPrefix(line, abs) {
		return line[len(abs):]
	}
	return stripColumns(line, columns(abs))
}

// stripColumns removes leading whitespace up to width columns; a tab that reaches past width leaves the rest of
// its columns as spaces.
func stripColumns(line string, width int) string {
	col := 0
	for i := 0; i < len(line); i++ {
		if col >= width {
			return line[i:]
		}
		switch line[i] {
		case ' ':
			col++
		case '\t':
			next := col + 4 - col%4
			if next > width {
				return strings.Repeat(" ", next-width) + line[i+1:]
			}
			col = next
		default:
			return line[i:]
		}
	}
	return ""
}

// columns is the width of leading whitespace, with tabs to the next multiple of 4.
func columns(ws string) int {
	col := 0
	for i := 0; i < len(ws); i++ {
		col = advance(col, ws[i])
	}
	return col
}

// isBlank says whether a line is whitespace only, as goldmark counts it.
func isBlank(line string) bool {
	for i := 0; i < len(line); i++ {
		if !util.IsSpace(line[i]) {
			return false
		}
	}
	return true
}
