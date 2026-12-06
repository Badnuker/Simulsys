package pluginhost_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/redact"
)

func TestLogPump_Truncation_Redaction_AndRateLimiting(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	pump := pluginhost.NewLogPump(logger, clk, pluginhost.LogPumpConfig{
		PluginID:      "ext.demo",
		PluginVersion: "1.0.0",
		Stream:        "stderr",
		MaxLineBytes:  pluginhost.MaxPluginLogLineBytes,
		Burst:         3,
		RefillPerSec:  1,
	})

	// Line 1: oversized line (10KB) -> MUST be truncated to <= 4096 bytes with truncated=true.
	bigLine := strings.Repeat("A", 10*1024)
	// Line 2: contains multiple credential formats -> MUST be redacted.
	credLine := "leaked node=sim_node_abc12345 data=sim_data_xyz98765 pat=sim_pat_secret99 Authorization: Bearer eyJhbGciOi.payload.sig password=SuperSecret123! dsn=postgres://admin:pgpass@127.0.0.1:5432/db"
	// Lines 3..8: exceed burst=3 -> lines 4..8 MUST be rate-limited (dropped).
	input := strings.Join([]string{
		bigLine,
		credLine,
		"line-3",
		"line-4-dropped",
		"line-5-dropped",
		"line-6-dropped",
	}, "\n") + "\n"

	pump.Pump(strings.NewReader(input))

	records := parseJSONLogLines(t, buf.Bytes())
	if len(records) != 3 {
		t.Fatalf("expected exactly 3 logged lines (burst=3), got %d:\n%s", len(records), buf.String())
	}

	// Verify truncation on record 0.
	line0, _ := records[0]["line"].(string)
	if len(line0) > pluginhost.MaxPluginLogLineBytes {
		t.Fatalf("expected truncated line <= %d bytes, got %d", pluginhost.MaxPluginLogLineBytes, len(line0))
	}
	if trunc, _ := records[0]["truncated"].(bool); !trunc {
		t.Fatalf("expected truncated=true on oversized line, got %+v", records[0])
	}
	if records[0]["plugin_id"] != "ext.demo" || records[0]["stream"] != "stderr" {
		t.Fatalf("unexpected structured fields: %+v", records[0])
	}

	// Verify credential redaction on record 1.
	line1, _ := records[1]["line"].(string)
	for _, secret := range []string{"sim_node_abc12345", "sim_data_xyz98765", "sim_pat_secret99", "eyJhbGciOi.payload.sig", "SuperSecret123!", "pgpass"} {
		if strings.Contains(line1, secret) {
			t.Fatalf("secret %q leaked in plugin log line: %s", secret, line1)
		}
	}
	if !strings.Contains(line1, redact.RedactedPlaceholder) {
		t.Fatalf("expected redacted placeholder in line: %s", line1)
	}

	// Advance virtual clock by 2 seconds -> token bucket refills and logs next line along with dropped_lines count.
	clk.Advance(2 * time.Second)
	buf.Reset()
	pump.Pump(strings.NewReader("recovered-line\n"))

	after := parseJSONLogLines(t, buf.Bytes())
	if len(after) != 1 {
		t.Fatalf("expected 1 line after clock advance refill, got %d:\n%s", len(after), buf.String())
	}
	if after[0]["line"] != "recovered-line" {
		t.Fatalf("unexpected line after refill: %+v", after[0])
	}
	if dropped, _ := after[0]["dropped_lines"].(float64); int(dropped) != 3 {
		t.Fatalf("expected dropped_lines=3 reported on recovery, got %+v", after[0])
	}
}

func parseJSONLogLines(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("invalid slog JSON line %q: %v", raw, err)
		}
		out = append(out, m)
	}
	return out
}
