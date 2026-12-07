package logging

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

const (
	FormatJSON = "json"
	FormatText = "text"
)

// ParseLevel maps SIMULSYS_LOG_LEVEL strings (debug/info/warn/error) to slog.Level, defaulting to info.
func ParseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// ParseFormat maps SIMULSYS_LOG_FORMAT strings (json/text) to canonical format names, defaulting to json.
func ParseFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case FormatText:
		return FormatText
	default:
		return FormatJSON
	}
}

// NewLogger constructs a structured slog.Logger configured by level and format.
func NewLogger(w io.Writer, levelStr, formatStr string) *slog.Logger {
	if w == nil {
		w = os.Stdout
	}
	opts := &slog.HandlerOptions{
		Level: ParseLevel(levelStr),
	}
	if ParseFormat(formatStr) == FormatText {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}
