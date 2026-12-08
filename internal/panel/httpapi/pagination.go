package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

var (
	errInvalidCursor = errors.New("invalid cursor")
	errInvalidLimit  = errors.New("limit must be a positive integer")
)

// parseCursorPagination parses standard UUID cursor ("after" or "cursor") and positive "limit" query params.
func parseCursorPagination(r *http.Request) (*uuid.UUID, int, error) {
	q := r.URL.Query()
	var after *uuid.UUID
	rawCursor := strings.TrimSpace(q.Get("after"))
	if rawCursor == "" {
		rawCursor = strings.TrimSpace(q.Get("cursor"))
	}
	if rawCursor != "" {
		id, err := uuid.Parse(rawCursor)
		if err != nil {
			return nil, 0, errInvalidCursor
		}
		after = &id
	}
	var limit int
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 {
			return nil, 0, errInvalidLimit
		}
		limit = n
	}
	return after, limit, nil
}
