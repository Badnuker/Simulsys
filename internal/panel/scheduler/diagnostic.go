package scheduler

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// DiagnosticBuildResult holds the full diagnostic JSON and the bounded inline JSON (<= MaxDiagnosticSummaryBytes).
type DiagnosticBuildResult struct {
	FullJSON   []byte
	InlineJSON []byte
	Overflowed bool
}

// BuildDiagnosticSummary appends the current attempt failure onto any previously persisted
// DiagnosticSummary and truncates the inline payload when it exceeds MaxDiagnosticSummaryBytes.
func BuildDiagnosticSummary(
	prevJSON []byte,
	evalID uuid.UUID,
	nodeID, leaseID *uuid.UUID,
	attemptNo int,
	fail failure,
	now time.Time,
) (DiagnosticBuildResult, error) {
	var previous DiagnosticSummary
	if len(prevJSON) > 0 {
		if err := json.Unmarshal(prevJSON, &previous); err != nil {
			return DiagnosticBuildResult{}, err
		}
	}
	diag := DiagnosticSummary{
		EvaluationID:  evalID.String(),
		ErrorCategory: fail.category,
		Message:       fail.message,
		Details:       fail.details,
		StderrTail:    fail.stderr,
		AttemptNo:     attemptNo,
		Attempts:      previous.Attempts,
	}
	if nodeID != nil && leaseID != nil {
		diag.NodeID, diag.LeaseID = nodeID.String(), leaseID.String()
		diag.Attempts = append(diag.Attempts, DiagnosticAttempt{
			AttemptNo:     attemptNo,
			NodeID:        diag.NodeID,
			LeaseID:       diag.LeaseID,
			ErrorCategory: fail.category,
			Message:       truncateUTF8(fail.message, 512),
			RecordedAt:    now,
		})
	}
	fullRaw, err := json.Marshal(diag)
	if err != nil {
		return DiagnosticBuildResult{}, err
	}
	if len(fullRaw) <= MaxDiagnosticSummaryBytes {
		return DiagnosticBuildResult{
			FullJSON:   fullRaw,
			InlineJSON: fullRaw,
			Overflowed: false,
		}, nil
	}

	diag.Overflow = true
	diag.Details, diag.StderrTail = nil, ""
	diag.Message = truncateUTF8(diag.Message, 1024)
	if len(diag.Attempts) > 3 {
		diag.Attempts = diag.Attempts[len(diag.Attempts)-3:]
	}
	for i := range diag.Attempts {
		diag.Attempts[i].Message = truncateUTF8(diag.Attempts[i].Message, 128)
	}
	inlineRaw, err := json.Marshal(diag)
	if err != nil {
		return DiagnosticBuildResult{}, err
	}
	return DiagnosticBuildResult{
		FullJSON:   fullRaw,
		InlineJSON: inlineRaw,
		Overflowed: true,
	}, nil
}

func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit - len("…")
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}
