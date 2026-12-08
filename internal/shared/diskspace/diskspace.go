package diskspace

// Stats reports available free bytes and total filesystem capacity bytes.
type Stats struct {
	FreeBytes  uint64
	TotalBytes uint64
}

// FreePercent returns the available free capacity percentage in [0, 100].
func (s Stats) FreePercent() float64 {
	if s.TotalBytes == 0 {
		return 0
	}
	return (float64(s.FreeBytes) * 100.0) / float64(s.TotalBytes)
}

// StatFunc probes filesystem free and total capacity for dir.
type StatFunc func(dir string) (Stats, error)
