package mdblock

// maxCells bounds the table of step 2 of Match: 4 Mi cells of 2 bytes (8 MB), which covers 2 000 × 2 000 blocks.
const maxCells = 4 << 20

// Pair says which old block an edited block keeps, if any.
//
// Only Kind and Markdown decide a pair and whether it changed. A caller always takes Indent, Separator, Parent and
// Depth from the new Split: a block that moved to another depth, or whose separator changed, still pairs unchanged.
type Pair struct {
	// Old is the index of the block in old that the edited block keeps, or -1: a new block.
	Old int
	// Changed says, when Old >= 0, that the Markdown differs, so the block needs a new version.
	Changed bool
}

// Match pairs the blocks of edited with those of old, so that blocks that didn't change keep what an app attaches to
// them (an ID, a version). The result has one Pair per block of edited, in order. Blocks of old that no Pair names
// were removed.
//
// Match works in three steps:
//
//  1. The common prefix and suffix of blocks equal in Kind and Markdown pair unchanged.
//  2. In the middle, a longest common subsequence of blocks equal in Kind and Markdown pairs unchanged. When
//     several exist, Match takes the one that a walk from the start finds when it skips an old block before an
//     edited one on ties; so when two blocks swap places, the one that moved up keeps its pair and the other one
//     is new.
//  3. Between two consecutive pairs (and before the first and after the last), the remaining blocks pair in
//     order where their kinds are equal, greedily from the start of the gap: each edited block takes the next old
//     block of its kind. These pairs are Changed (unless their Markdown happens to be equal).
//
// Every other block of edited is new (Old -1). The result depends only on the inputs. Only Kind and Markdown are
// compared (see Pair).
//
// Step 2 keeps a table of len(middle of old) × len(middle of edited) 16-bit lengths, at most 4 Mi cells (8 MB),
// which covers 2 000 blocks on each side. When the middles are larger than that, Match skips step 2 and pairs the
// whole middle with step 3 alone: in order, by kind, so unchanged blocks there may pair as Changed or as new. Step 3
// takes time linear in the size of the gap.
func Match(old, edited []Block) []Pair {
	pairs := make([]Pair, len(edited))
	for i := range pairs {
		pairs[i].Old = -1
	}
	p := 0
	for p < len(old) && p < len(edited) && sameBlock(old[p], edited[p]) {
		pairs[p].Old = p
		p++
	}
	q := 0
	for q < len(old)-p && q < len(edited)-p && sameBlock(old[len(old)-1-q], edited[len(edited)-1-q]) {
		pairs[len(edited)-1-q].Old = len(old) - 1 - q
		q++
	}

	oFrom, nFrom := p, p
	for _, a := range lcs(old[p:len(old)-q], edited[p:len(edited)-q]) {
		o, n := p+a[0], p+a[1]
		pairByKind(old, edited, pairs, oFrom, o, nFrom, n)
		pairs[n].Old = o
		oFrom, nFrom = o+1, n+1
	}
	pairByKind(old, edited, pairs, oFrom, len(old)-q, nFrom, len(edited)-q)
	return pairs
}

// sameBlock is the equality of steps 1 and 2: Kind and Markdown.
func sameBlock(a, b Block) bool {
	return a.Kind == b.Kind && a.Markdown == b.Markdown
}

// pairByKind pairs old[oFrom:oTo] and edited[nFrom:nTo] in order where their kinds are equal: each edited block
// takes the next old block of its kind after the last one taken.
func pairByKind(old, edited []Block, pairs []Pair, oFrom, oTo, nFrom, nTo int) {
	if oFrom >= oTo || nFrom >= nTo {
		return
	}
	byKind := make(map[Kind][]int) // the old blocks of each kind, in order
	for k := oFrom; k < oTo; k++ {
		byKind[old[k].Kind] = append(byKind[old[k].Kind], k)
	}
	next := make(map[Kind]int) // the first unused position in byKind[kind]
	o := oFrom                 // old blocks before o can't be taken any more
	for n := nFrom; n < nTo && o < oTo; n++ {
		kind := edited[n].Kind
		idx, i := byKind[kind], next[kind]
		for i < len(idx) && idx[i] < o {
			i++
		}
		next[kind] = i
		if i == len(idx) {
			continue
		}
		k := idx[i]
		pairs[n] = Pair{Old: k, Changed: old[k].Markdown != edited[n].Markdown}
		o = k + 1
		next[kind] = i + 1
	}
}

// lcs is a longest common subsequence of a and b by Kind and Markdown, as index pairs in increasing order.
func lcs(a, b []Block) [][2]int {
	n, m := len(a), len(b)
	// Within maxCells, min(n, m) <= 2 048, so the lengths fit in 16 bits.
	if n == 0 || m == 0 || n > maxCells/m {
		return nil
	}
	ka, kb := keys(a, b)
	w := m + 1
	dp := make([]uint16, (n+1)*w) // dp[i*w+j]: the LCS length of a[i:] and b[j:]
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			switch {
			case ka[i] == kb[j]:
				dp[i*w+j] = dp[(i+1)*w+j+1] + 1
			case dp[(i+1)*w+j] >= dp[i*w+j+1]:
				dp[i*w+j] = dp[(i+1)*w+j]
			default:
				dp[i*w+j] = dp[i*w+j+1]
			}
		}
	}
	var out [][2]int
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case ka[i] == kb[j]:
			out = append(out, [2]int{i, j})
			i++
			j++
		case dp[(i+1)*w+j] >= dp[i*w+j+1]:
			i++
		default:
			j++
		}
	}
	return out
}

// keys numbers the distinct (Kind, Markdown) of a and b, so that the table compares integers.
func keys(a, b []Block) (ka, kb []int) {
	type key struct {
		kind     Kind
		markdown string
	}
	ids := make(map[key]int, len(a)+len(b))
	number := func(bs []Block) []int {
		out := make([]int, len(bs))
		for i, blk := range bs {
			k := key{blk.Kind, blk.Markdown}
			id, ok := ids[k]
			if !ok {
				id = len(ids)
				ids[k] = id
			}
			out[i] = id
		}
		return out
	}
	return number(a), number(b)
}
