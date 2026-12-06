package stageddag

import "time"

// MaxLiveProgressUnitLogBytes enforces the 64KB cumulative rolling log cap per Work Unit
// in Panel's in-memory live_progress snapshot (mirroring Judge Node's ProgressCoalescer cap).
const MaxLiveProgressUnitLogBytes = 64 * 1024

// LiveProgressSnapshot is the zero-DB-write in-memory progress view for an active Evaluation
// exposed (after role and assessment visibility redaction) via GET /api/v1/evaluations/{id}.
type LiveProgressSnapshot struct {
	CompletedCases int32               `json:"completed_cases"`
	TotalCases     int32               `json:"total_cases"`
	Stages         []LiveStageProgress `json:"stages,omitempty"`
	UpdatedAt      time.Time           `json:"updated_at"`
}

// LiveStageProgress aggregates in-memory case progress for a single Stage of an active Evaluation.
type LiveStageProgress struct {
	StageID        string             `json:"stage_id"`
	CompletedCases int32              `json:"completed_cases"`
	TotalCases     int32              `json:"total_cases"`
	Units          []LiveUnitProgress `json:"units,omitempty"`
}

// LiveUnitProgress holds the bounded in-memory case progress and rolling log tail for one Work Unit.
type LiveUnitProgress struct {
	UnitID         string    `json:"unit_id"`
	CompletedCases int32     `json:"completed_cases"`
	TotalCases     int32     `json:"total_cases"`
	LogTail        string    `json:"log_tail,omitempty"`
	LogTruncated   bool      `json:"log_truncated,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`
}
