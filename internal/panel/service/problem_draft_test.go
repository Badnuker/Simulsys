package service

import (
	"bytes"
	"encoding/json"
	"testing"
)

// TestValidateDraftConfig verifies that draft validation allows incomplete configs
// but rejects invalid JSON or non-object types.
func TestValidateDraftConfig(t *testing.T) {
	tests := []struct {
		name    string
		input   []byte
		wantErr bool
	}{
		{
			name:    "empty is valid (normalized to {})",
			input:   []byte(""),
			wantErr: false,
		},
		{
			name:    "empty object is valid",
			input:   []byte("{}"),
			wantErr: false,
		},
		{
			name:    "incomplete object is valid (missing required fields)",
			input:   []byte(`{"question": "What is 2+2?", "options": ["3", "4", "5"]}`),
			wantErr: false,
		},
		{
			name:    "null is rejected",
			input:   []byte("null"),
			wantErr: true,
		},
		{
			name:    "array is rejected",
			input:   []byte("[]"),
			wantErr: true,
		},
		{
			name:    "string is rejected",
			input:   []byte(`"hello"`),
			wantErr: true,
		},
		{
			name:    "number is rejected",
			input:   []byte("42"),
			wantErr: true,
		},
		{
			name:    "invalid JSON is rejected",
			input:   []byte(`{bad json}`),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDraftConfig(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateDraftConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestNormalizeJSONObject verifies that empty/null inputs are normalized to {}.
func TestNormalizeJSONObject(t *testing.T) {
	tests := []struct {
		name  string
		input json.RawMessage
		want  string
	}{
		{
			name:  "empty normalizes to {}",
			input: []byte(""),
			want:  "{}",
		},
		{
			name:  "whitespace normalizes to {}",
			input: []byte("  \t\n  "),
			want:  "{}",
		},
		{
			name:  "null normalizes to {}",
			input: []byte("null"),
			want:  "{}",
		},
		{
			name:  "object is preserved",
			input: []byte(`{"key": "value"}`),
			want:  `{"key": "value"}`,
		},
		{
			name:  "whitespace around object is trimmed",
			input: []byte(`  {"key": "value"}  `),
			want:  `{"key": "value"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeJSONObject(tt.input)
			if !bytes.Equal(got, []byte(tt.want)) {
				t.Errorf("normalizeJSONObject() = %s, want %s", got, tt.want)
			}
		})
	}
}
