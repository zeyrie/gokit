package mdblock

import "math"

// Pair says which old block an edited block keeps, if any.
type Pair struct {
	// Old is the index of the block in old that the edited block keeps, or -1: a new block.
	Old int
	// Changed says, when Old >= 0, that the Markdown (or kind) differs, so the block needs a new version.
	Changed bool
}

// Match pairs the blocks of edited with those of old, so that blocks that didn't change keep what an app attaches to
// them (an ID, a version). The result has one Pair per block of edited, in order. Blocks of old that no Pair names
// were removed.
//
// Match works in three steps:
//
//  1. The common prefix and suffix of blocks equal in Kind, Markdown and Depth pair unchanged.
//  2. In the middle, a longest common subsequence of blocks equal in Kind and Markdown pairs unchanged. When
//     several exist, Match takes the one that a walk from the start finds when it skips an old block before an
//     edited one on ties; so when two blocks swap places, the one that moved up keeps its pair and the other one
//     is new.
//  3. Between two consecutive pairs (and before the first and after the last), the remaining blocks pair in
//     order where their kinds are equal, greedily from the start of the gap: each edited block takes the next old
//     block of its kind. These pairs are Changed (unless their Markdown happens to be equal).
//
// Every other block of edited is new (Old -1). The result depends only on the inputs.
//
// Step 2 keeps a table of len(middle of old) × len(middle of edited) 16-bit lengths: 8 MB for 2 000 blocks on each
// side, which is the size Match is meant for. A middle with more than 65 535 blocks on both sides skips step 2.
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

// sameBlock is the equality of the trimmed prefix and suffix.
func sameBlock(a, b Block) bool {
	return a.Kind == b.Kind && a.Depth == b.Depth && a.Markdown == b.Markdown
}

// pairByKind pairs old[oFrom:oTo] and edited[nFrom:nTo] in order where their kinds are equal.
func pairByKind(old, edited []Block, pairs []Pair, oFrom, oTo, nFrom, nTo int) {
	o := oFrom
	for n := nFrom; n < nTo && o < oTo; n++ {
		for k := o; k < oTo; k++ {
			if old[k].Kind == edited[n].Kind {
				pairs[n] = Pair{Old: k, Changed: old[k].Markdown != edited[n].Markdown}
				o = k + 1
				break
			}
		}
	}
}

// lcs is a longest common subsequence of a and b by Kind and Markdown, as index pairs in increasing order.
func lcs(a, b []Block) [][2]int {
	n, m := len(a), len(b)
	if n == 0 || m == 0 || min(n, m) > math.MaxUint16 {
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
