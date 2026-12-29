package layout

import (
	"sort"
	"time"

	"github.com/shaoyanji/fotopress/internal/project"
)

// DefaultEventGap separates events: a pause longer than this starts a new one.
const DefaultEventGap = 6 * time.Hour

// Visible returns the non-hidden photos sorted by capture time then path.
func Visible(photos []project.PhotoRef) []project.PhotoRef {
	out := make([]project.PhotoRef, 0, len(photos))
	for _, p := range photos {
		if !p.Hidden {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Taken.Equal(out[j].Taken) {
			return out[i].Taken.Before(out[j].Taken)
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// ClusterEvents groups time-sorted photos into events separated by gaps
// longer than gap.
func ClusterEvents(sorted []project.PhotoRef, gap time.Duration) [][]project.PhotoRef {
	if gap <= 0 {
		gap = DefaultEventGap
	}
	var events [][]project.PhotoRef
	for i, p := range sorted {
		if i == 0 || p.Taken.Sub(sorted[i-1].Taken) > gap {
			events = append(events, nil)
		}
		events[len(events)-1] = append(events[len(events)-1], p)
	}
	return events
}
