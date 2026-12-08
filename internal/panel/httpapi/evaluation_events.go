package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/gradereport"
)

const defaultSSEKeepaliveInterval = 15 * time.Second

func isTerminalEvaluationStatus(status string) bool {
	switch status {
	case gradereport.StatusCompleted,
		gradereport.StatusFailed,
		gradereport.StatusCanceled,
		gradereport.StatusAwaitingReview:
		return true
	default:
		return false
	}
}

func (h *SubmissionHandler) handleEvaluationEvents(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFromContext(r.Context())
	if !ok {
		WriteError(w, r, http.StatusUnauthorized, CodeUnauthorized, "authentication required", nil)
		return
	}
	evalID, err := uuid.Parse(strings.TrimSpace(r.PathValue("evaluation_id")))
	if err != nil {
		WriteError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid evaluation_id", nil)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "streaming unsupported", nil)
		return
	}

	// Subscribe BEFORE initial read so no state transition or progress tick can slip between snapshot and subscribe.
	var (
		ch          <-chan []byte
		unsubscribe func()
	)
	if broker := h.submissions.EventBroker(); broker != nil {
		ch, unsubscribe = broker.Subscribe(auth.EvaluationEventTopic(evalID))
		defer unsubscribe()
	}

	// Reuse full GetEvaluation authz and two-phase visibility redaction before switching to text/event-stream.
	initial, err := h.submissions.GetEvaluation(r.Context(), p, evalID)
	if err != nil {
		writeServiceError(w, r, "submission", err)
		return
	}

	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream; charset=utf-8")
	hdr.Set("Cache-Control", "no-cache, no-transform")
	hdr.Set("Connection", "keep-alive")
	hdr.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	var lastPayload []byte
	writeSnapshot := func(view service.EvaluationView) error {
		payload, err := json.Marshal(map[string]any{"evaluation": view})
		if err != nil {
			return err
		}
		// Skip identical redacted snapshots so hidden progress ticks under during_assessment=none emit zero frames.
		if bytes.Equal(payload, lastPayload) {
			return nil
		}
		lastPayload = payload
		if _, err := io.WriteString(w, "event: evaluation\ndata: "); err != nil {
			return err
		}
		if _, err := w.Write(payload); err != nil {
			return err
		}
		if _, err := io.WriteString(w, "\n\n"); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	}

	if err := writeSnapshot(initial); err != nil {
		return
	}
	if isTerminalEvaluationStatus(initial.Status) || ch == nil {
		return
	}

	keepaliveInterval := h.sseKeepaliveInterval
	if keepaliveInterval <= 0 {
		keepaliveInterval = defaultSSEKeepaliveInterval
	}
	ticker := time.NewTicker(keepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case _, open := <-ch:
			if !open {
				return
			}
			// Coalesce any burst of queued notifications into one freshly redacted read.
		drain:
			for {
				select {
				case _, stillOpen := <-ch:
					if !stillOpen {
						break drain
					}
				default:
					break drain
				}
			}

			view, err := h.submissions.GetEvaluation(r.Context(), p, evalID)
			if err != nil {
				return
			}
			if err := writeSnapshot(view); err != nil {
				return
			}
			if isTerminalEvaluationStatus(view.Status) {
				return
			}
		}
	}
}
