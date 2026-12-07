package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestNewLogger_JSONAndLevels(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, "warn", "json")
	logger.Debug("debug-hidden")
	logger.Info("info-hidden")
	logger.Warn("warn-visible", "k", "v")
	logger.Error("error-visible")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 log lines at warn level, got %d: %q", len(lines), buf.String())
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("expected valid JSON log line, got %q: %v", lines[0], err)
	}
	if rec["msg"] != "warn-visible" || rec["k"] != "v" {
		t.Fatalf("unexpected JSON record: %+v", rec)
	}
}

func TestNewLogger_TextFormatAndDebugLevel(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, "DEBUG", "TEXT")
	logger.Debug("debug-visible", "n", 42)

	out := buf.String()
	if !strings.Contains(out, "level=DEBUG") || !strings.Contains(out, "msg=debug-visible") || !strings.Contains(out, "n=42") {
		t.Fatalf("expected text slog output, got %q", out)
	}
}

func TestNewLogger_DefaultsToInfoJSON(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, "", "")
	logger.Debug("hidden")
	logger.Info("shown")

	out := strings.TrimSpace(buf.String())
	var rec map[string]any
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatalf("expected default JSON output, got %q: %v", out, err)
	}
	if rec["level"] != slog.LevelInfo.String() || rec["msg"] != "shown" {
		t.Fatalf("unexpected default log record: %+v", rec)
	}
}
