package diskspace

import (
	"math"
	"testing"
)

func TestStat_TempDirReportsPositiveCapacity(t *testing.T) {
	st, err := Stat(t.TempDir())
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if st.TotalBytes == 0 {
		t.Fatalf("expected TotalBytes > 0, got %+v", st)
	}
	if st.FreeBytes > st.TotalBytes {
		t.Fatalf("expected FreeBytes <= TotalBytes, got %+v", st)
	}
	pct := st.FreePercent()
	if pct < 0 || pct > 100 {
		t.Fatalf("expected FreePercent in [0,100], got %v", pct)
	}
}

func TestStats_FreePercent(t *testing.T) {
	if got := (Stats{FreeBytes: 0, TotalBytes: 0}).FreePercent(); got != 0 {
		t.Fatalf("expected 0 when total=0, got %v", got)
	}
	got := (Stats{FreeBytes: 15, TotalBytes: 100}).FreePercent()
	if math.Abs(got-15.0) > 1e-9 {
		t.Fatalf("expected 15.0, got %v", got)
	}
}
