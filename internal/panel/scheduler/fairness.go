package scheduler

import (
	"bytes"
	"slices"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/store"
)

// DispatchPriority computes the effective aging-adjusted priority tier (0 = highest, 3 = lowest).
func DispatchPriority(priority string, queuedAt, now time.Time) int {
	var tier int
	switch priority {
	case store.WorkUnitPriorityNormalSubmission:
		tier = 1
	case store.WorkUnitPrioritySingleRejudge:
		tier = 2
	case store.WorkUnitPriorityBatchRejudge:
		tier = 3
	}
	return tier - min(tier, max(0, int(now.Sub(queuedAt)/priorityAgeInterval)))
}

// FairnessCursor tracks per-tier round-robin user fairness across consecutive dispatch passes.
type FairnessCursor struct {
	lastServed [4]uuid.UUID
}

// FairCandidateMeta supplies the pure ordering fields required by VisitFairly.
type FairCandidateMeta struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Priority  string
	UpdatedAt time.Time
}

// VisitFairly traverses candidates in deterministic 4-tier aging + per-user round-robin order.
// Each user earns at most one successful dispatch per round even if some of its Work Units cannot run.
func VisitFairly[T any](
	cursor *FairnessCursor,
	candidates []T,
	meta func(T) FairCandidateMeta,
	now time.Time,
	tryDispatch func(T) (dispatched bool, stop bool),
) {
	if len(candidates) == 0 {
		return
	}
	sorted := slices.Clone(candidates)
	slices.SortFunc(sorted, func(a, b T) int {
		ma, mb := meta(a), meta(b)
		if cmp := ma.UpdatedAt.Compare(mb.UpdatedAt); cmp != 0 {
			return cmp
		}
		return bytes.Compare(ma.ID[:], mb.ID[:])
	})

	var tiers [4]map[uuid.UUID][]int
	for i, candidate := range sorted {
		m := meta(candidate)
		tier := DispatchPriority(m.Priority, m.UpdatedAt, now)
		if tiers[tier] == nil {
			tiers[tier] = make(map[uuid.UUID][]int)
		}
		tiers[tier][m.UserID] = append(tiers[tier][m.UserID], i)
	}

	for tier, byUser := range tiers {
		if len(byUser) == 0 {
			continue
		}
		users := make([]uuid.UUID, 0, len(byUser))
		for user := range byUser {
			users = append(users, user)
		}
		slices.SortFunc(users, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })

		var last uuid.UUID
		if cursor != nil {
			last = cursor.lastServed[tier]
		}
		start := 0
		for start < len(users) && bytes.Compare(users[start][:], last[:]) <= 0 {
			start++
		}

		for remaining := len(sorted); remaining != 0; {
			before := remaining
			for i := range users {
				user := users[(start+i)%len(users)]
				for len(byUser[user]) != 0 {
					indices := byUser[user]
					byUser[user] = indices[1:]
					remaining--
					dispatched, stop := tryDispatch(sorted[indices[0]])
					if dispatched && cursor != nil {
						cursor.lastServed[tier] = user
					}
					if stop {
						return
					}
					if dispatched {
						break
					}
				}
			}
			if before == remaining {
				break
			}
		}
	}
}
