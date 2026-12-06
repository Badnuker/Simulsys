package pluginsdk

import (
	"fmt"
	"strings"
)

const (
	// DefaultBatchSize is the default maximum number of test cases packed into one Stage Unit.
	DefaultBatchSize = 4
)

// CaseItem describes a single test case packed into a Stage Unit batch payload.
type CaseItem struct {
	CaseID     string         `json:"case_id"`
	InputPath  string         `json:"input_path"`
	OutputPath string         `json:"output_path,omitempty"`
	Visibility string         `json:"visibility,omitempty"`
	Points     float64        `json:"points,omitempty"`
	Meta       map[string]any `json:"meta,omitempty"`
}

// BatchOptions controls how BatchCases splits a slice of cases into balanced Stage Units.
type BatchOptions struct {
	StageID       string
	UnitPrefix    string
	BatchSize     int
	FailFast      bool
	FailFastGroup string
}

// CaseBatch is a single balanced Stage Unit payload emitted by BatchCases.
type CaseBatch struct {
	UnitID        string     `json:"unit_id"`
	BatchIndex    int        `json:"batch_index"`
	FailFast      bool       `json:"fail_fast,omitempty"`
	FailFastGroup string     `json:"fail_fast_group,omitempty"`
	Cases         []CaseItem `json:"cases"`
}

// BatchCases splits cases into balanced CaseBatch units of at most opts.BatchSize
// (defaulting to DefaultBatchSize = 4), preserving original case order and assigning a
// deterministic FailFastGroup to every batch when opts.FailFast is true.
func BatchCases(cases []CaseItem, opts BatchOptions) []CaseBatch {
	n := len(cases)
	if n == 0 {
		return nil
	}

	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultBatchSize
	}

	prefix := strings.TrimSpace(opts.UnitPrefix)
	if prefix == "" {
		prefix = "batch"
	}

	var ffGroup string
	if opts.FailFast {
		ffGroup = strings.TrimSpace(opts.FailFastGroup)
		if ffGroup == "" {
			stageID := strings.TrimSpace(opts.StageID)
			if stageID == "" {
				stageID = "default"
			}
			ffGroup = "ff:" + stageID
		}
	}

	numBatches := (n + batchSize - 1) / batchSize
	base := n / numBatches
	rem := n % numBatches

	batches := make([]CaseBatch, 0, numBatches)
	offset := 0
	for i := range numBatches {
		sz := base
		if i < rem {
			sz++
		}
		chunk := make([]CaseItem, sz)
		copy(chunk, cases[offset:offset+sz])
		offset += sz

		batches = append(batches, CaseBatch{
			UnitID:        fmt.Sprintf("%s_%03d", prefix, i+1),
			BatchIndex:    i,
			FailFast:      opts.FailFast,
			FailFastGroup: ffGroup,
			Cases:         chunk,
		})
	}
	return batches
}
