package ingest

import (
	"sort"
	"time"
)

// Burst thresholds from the project spec.
const (
	BurstHashDistance     = 8
	BurstNearHashDistance = 14
	BurstTimeWindow       = 4 * time.Second
)

// Burst is a group of near-duplicate photos. Primary is the best-scoring
// member; the rest are hidden duplicates the user can swap in.
type Burst struct {
	Primary *Photo
	Members []*Photo // includes Primary, ordered by descending score
}

// Similar reports whether two photos belong to the same burst.
func Similar(a, b *Photo) bool {
	d := Hamming(a.DHash, b.DHash)
	if d <= BurstHashDistance {
		return true
	}
	dt := a.Taken.Sub(b.Taken)
	if dt < 0 {
		dt = -dt
	}
	return dt <= BurstTimeWindow && d <= BurstNearHashDistance
}

// ClusterBursts groups photos with union-find over pairwise similarity and
// selects the highest-scoring photo of each group as primary. Output groups
// are ordered by the capture time of their primary; every input photo appears
// in exactly one group.
func ClusterBursts(photos []*Photo) []Burst {
	n := len(photos)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if Similar(photos[i], photos[j]) {
				ri, rj := find(i), find(j)
				if ri != rj {
					parent[rj] = ri
				}
			}
		}
	}
	groups := map[int][]*Photo{}
	var order []int
	for i := 0; i < n; i++ {
		r := find(i)
		if _, ok := groups[r]; !ok {
			order = append(order, r)
		}
		groups[r] = append(groups[r], photos[i])
	}
	out := make([]Burst, 0, len(order))
	for _, r := range order {
		m := groups[r]
		sort.SliceStable(m, func(a, b int) bool {
			if m[a].Score != m[b].Score {
				return m[a].Score > m[b].Score
			}
			return m[a].Path < m[b].Path
		})
		out = append(out, Burst{Primary: m[0], Members: m})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Primary.Taken.Before(out[j].Primary.Taken)
	})
	return out
}
