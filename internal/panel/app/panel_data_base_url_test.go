package app

import (
	"testing"

	"simulsys/internal/panel/config"
)

func TestPanel_DataBaseURL_PrefersInternalDataBaseURL(t *testing.T) {
	t.Run("uses trimmed InternalDataBaseURL when configured", func(t *testing.T) {
		p := &Panel{
			cfg: config.PanelConfig{
				InternalDataBaseURL: " http://panel:2077/// ",
			},
		}
		if got := p.DataBaseURL(); got != "http://panel:2077" {
			t.Fatalf("expected http://panel:2077, got %q", got)
		}
	})

	t.Run("falls back to empty when neither InternalDataBaseURL nor httpListener is set", func(t *testing.T) {
		p := &Panel{}
		if got := p.DataBaseURL(); got != "" {
			t.Fatalf("expected empty fallback, got %q", got)
		}
	})
}
