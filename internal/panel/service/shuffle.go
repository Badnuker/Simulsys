package service

import (
	"crypto/sha256"
	"encoding/json"
	"math/rand/v2"
	"strings"

	"github.com/google/uuid"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
)

func deterministicShuffleSeed(domain string, parts ...string) [32]byte {
	h := sha256.New()
	h.Write([]byte(domain))
	for _, p := range parts {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	var seed [32]byte
	h.Sum(seed[:0])
	return seed
}

func shuffleSliceDeterministic[T any](items []T, seed [32]byte) {
	if len(items) < 2 {
		return
	}
	rng := rand.New(rand.NewChaCha8(seed))
	rng.Shuffle(len(items), func(i, j int) {
		items[i], items[j] = items[j], items[i]
	})
}

// shuffleObjectiveOptionsInMap deterministically permutes options for single_choice and multi_choice
// objective objects in-place. true_false and fill_blank are never shuffled.
func shuffleObjectiveOptionsInMap(obj map[string]any, attemptID, revisionID uuid.UUID, memberID string) bool {
	if obj == nil {
		return false
	}
	kind, _ := obj["kind"].(string)
	if kind != "single_choice" && kind != "multi_choice" {
		return false
	}
	opts, ok := obj["options"].([]any)
	if !ok || len(opts) < 2 {
		return false
	}
	seed := deterministicShuffleSeed("simulsys:shuffle:options:v1", attemptID.String(), revisionID.String(), memberID)
	shuffleSliceDeterministic(opts, seed)
	obj["options"] = opts
	return true
}

func shuffleObjectiveOptionsInJSON(raw json.RawMessage, attemptID, revisionID uuid.UUID, memberID string) json.RawMessage {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return raw
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return raw
	}
	if !shuffleObjectiveOptionsInMap(obj, attemptID, revisionID, memberID) {
		return raw
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// applyAssessmentShuffleToRevision applies deterministic attempt-seeded shuffling to a student-facing
// Assessment item RevisionPublicView. Shared Problem Group statement_md stays pinned at the top,
// and true_false items are never shuffled.
func applyAssessmentShuffleToRevision(pub *RevisionPublicView, attemptID, revisionID uuid.UUID, shuffleItems, shuffleOptions bool) {
	if pub == nil || attemptID == uuid.Nil || (!shuffleItems && !shuffleOptions) {
		return
	}
	if pub.ProblemKind == store.ProblemKindGroup {
		if shuffleItems && len(pub.GroupMembers) > 1 {
			seed := deterministicShuffleSeed("simulsys:shuffle:items:v1", attemptID.String(), revisionID.String())
			shuffleSliceDeterministic(pub.GroupMembers, seed)
		}
		if shuffleOptions {
			for i := range pub.GroupMembers {
				pub.GroupMembers[i].PublicProblemConfig = shuffleObjectiveOptionsInJSON(
					pub.GroupMembers[i].PublicProblemConfig,
					attemptID,
					revisionID,
					pub.GroupMembers[i].MemberID,
				)
			}
		}
		return
	}
	if shuffleOptions {
		pub.PublicProblemConfig = shuffleObjectiveOptionsInJSON(pub.PublicProblemConfig, attemptID, revisionID, "")
	}
}

// applyAssessmentShuffleToReport applies the exact same deterministic attempt-seeded shuffling
// to a student's Grade Report view so post-submission report review matches solving order.
func applyAssessmentShuffleToReport(report *gradereport.GradeReport, memberEvals []MemberEvaluationView, attemptID, revisionID uuid.UUID, memberID string, shuffleItems, shuffleOptions bool) {
	if attemptID == uuid.Nil || (!shuffleItems && !shuffleOptions) {
		return
	}
	if len(memberEvals) > 0 {
		if shuffleItems && len(memberEvals) > 1 {
			seed := deterministicShuffleSeed("simulsys:shuffle:items:v1", attemptID.String(), revisionID.String())
			shuffleSliceDeterministic(memberEvals, seed)
		}
		if shuffleOptions {
			for i := range memberEvals {
				if memberEvals[i].Report == nil || memberEvals[i].Report.Metrics == nil {
					continue
				}
				if objMap, ok := memberEvals[i].Report.Metrics["objective"].(map[string]any); ok {
					shuffleObjectiveOptionsInMap(objMap, attemptID, revisionID, memberEvals[i].MemberID)
				}
			}
		}
		return
	}
	if shuffleOptions && report != nil && report.Metrics != nil {
		if objMap, ok := report.Metrics["objective"].(map[string]any); ok {
			shuffleObjectiveOptionsInMap(objMap, attemptID, revisionID, memberID)
		}
	}
}
