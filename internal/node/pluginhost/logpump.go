package pluginhost

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/redact"
)

const (
	// MaxPluginLogLineBytes is the strict 4KB per-line truncation cap for external plugin stdout/stderr.
	MaxPluginLogLineBytes = 4096
	// DefaultLogBurst is the default token-bucket burst size for plugin stdout/stderr lines.
	DefaultLogBurst = 50
	// DefaultLogRefillPerSec is the default steady-state line rate per second.
	DefaultLogRefillPerSec = 20.0
)

var (
	bearerSecretPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._\-~+/]+=*`)
	urlCredsPattern     = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://[^/\s:@]+:)([^/\s@]+)(@)`)
	kvSecretPattern     = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api[_-]?key|credential)\s*([:=])\s*("[^"]*"|'[^']*'|[^\s,;]+)`)
)

// RedactPluginLogLine masks Simulsys tokens, Bearer credentials, URL passwords, and key-value secrets.
func RedactPluginLogLine(line string) string {
	if line == "" {
		return line
	}
	s := redact.String(line)
	s = bearerSecretPattern.ReplaceAllString(s, "Bearer "+redact.RedactedPlaceholder)
	s = urlCredsPattern.ReplaceAllString(s, "${1}"+redact.RedactedPlaceholder+"${3}")
	s = kvSecretPattern.ReplaceAllString(s, "${1}${2}"+redact.RedactedPlaceholder)
	return s
}

// LogPumpConfig configures per-stream subprocess output governance.
type LogPumpConfig struct {
	PluginID      string
	PluginVersion string
	Stream        string // "stdout" or "stderr"
	MaxLineBytes  int
	Burst         int
	RefillPerSec  float64
}

// LogPump captures a subprocess stdout/stderr stream, enforcing per-line truncation (4KB),
// clock-driven token-bucket rate limiting, and credential redaction before emitting structured slog logs.
type LogPump struct {
	logger *slog.Logger
	clk    clock.Clock
	cfg    LogPumpConfig

	mu         sync.Mutex
	tokens     float64
	lastRefill time.Time
	dropped    int
}

// NewLogPump constructs a LogPump with safe defaults.
func NewLogPump(logger *slog.Logger, clk clock.Clock, cfg LogPumpConfig) *LogPump {
	if logger == nil {
		logger = slog.Default()
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	if cfg.MaxLineBytes <= 0 {
		cfg.MaxLineBytes = MaxPluginLogLineBytes
	}
	if cfg.Burst <= 0 {
		cfg.Burst = DefaultLogBurst
	}
	if cfg.RefillPerSec <= 0 {
		cfg.RefillPerSec = DefaultLogRefillPerSec
	}
	if cfg.Stream == "" {
		cfg.Stream = "stdout"
	}
	return &LogPump{
		logger:     logger,
		clk:        clk,
		cfg:        cfg,
		tokens:     float64(cfg.Burst),
		lastRefill: clk.Now(),
	}
}

// Pump drains r until EOF, logging each governed line through the configured slog.Logger.
func (p *LogPump) Pump(r io.Reader) {
	if r == nil {
		return
	}
	br := bufio.NewReaderSize(r, 8192)
	for {
		line, truncated, err := readBoundedLine(br, p.cfg.MaxLineBytes)
		if len(line) > 0 || truncated {
			p.emitLine(line, truncated)
		}
		if err != nil {
			return
		}
	}
}

func (p *LogPump) emitLine(raw string, truncated bool) {
	cleaned := RedactPluginLogLine(raw)
	if len(cleaned) > p.cfg.MaxLineBytes {
		cleaned = cleaned[:p.cfg.MaxLineBytes]
		truncated = true
	}

	allowed, dropped := p.takeToken()
	if !allowed {
		return
	}

	attrs := []any{
		slog.String("plugin_id", p.cfg.PluginID),
		slog.String("plugin_version", p.cfg.PluginVersion),
		slog.String("stream", p.cfg.Stream),
		slog.String("line", cleaned),
	}
	if truncated {
		attrs = append(attrs, slog.Bool("truncated", true))
	}
	if dropped > 0 {
		attrs = append(attrs, slog.Int("dropped_lines", dropped))
	}
	if p.cfg.Stream == "stderr" {
		p.logger.Warn("external plugin stderr", attrs...)
	} else {
		p.logger.Info("external plugin stdout", attrs...)
	}
}

func (p *LogPump) takeToken() (allowed bool, droppedBefore int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.clk.Now()
	if elapsed := now.Sub(p.lastRefill); elapsed > 0 {
		p.tokens += elapsed.Seconds() * p.cfg.RefillPerSec
		maxBurst := float64(p.cfg.Burst)
		if p.tokens > maxBurst {
			p.tokens = maxBurst
		}
		p.lastRefill = now
	}
	if p.tokens < 1.0 {
		p.dropped++
		return false, 0
	}
	p.tokens -= 1.0
	dropped := p.dropped
	p.dropped = 0
	return true, dropped
}

// readBoundedLine reads a single '\n'-delimited line, keeping at most maxBytes of payload
// and draining any remaining bytes on that line without allocating unbounded memory.
func readBoundedLine(br *bufio.Reader, maxBytes int) (string, bool, error) {
	var buf bytes.Buffer
	truncated := false

	for {
		chunk, err := br.ReadSlice('\n')
		hasNewline := len(chunk) > 0 && chunk[len(chunk)-1] == '\n'
		data := chunk
		if hasNewline {
			data = data[:len(data)-1]
			if len(data) > 0 && data[len(data)-1] == '\r' {
				data = data[:len(data)-1]
			}
		}

		if len(data) > 0 {
			remaining := maxBytes - buf.Len()
			if remaining > 0 {
				if len(data) <= remaining {
					buf.Write(data)
				} else {
					buf.Write(data[:remaining])
					truncated = true
				}
			} else {
				truncated = true
			}
		}

		if err == nil {
			// Completed full line ending in '\n'.
			return strings.TrimRight(buf.String(), "\r"), truncated, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		// EOF or read error.
		return strings.TrimRight(buf.String(), "\r"), truncated, err
	}
}
