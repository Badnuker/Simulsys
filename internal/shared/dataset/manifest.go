// Package dataset defines the canonical Dataset Manifest exchanged by Panel and Judge Node.
package dataset

const FormatVersion = 1

// Manifest field and entry order affect the digest of the canonical JSON.
type Manifest struct {
	FormatVersion int     `json:"format_version"`
	Entries       []Entry `json:"entries"`
}

// Entry describes a single file in an immutable dataset.
type Entry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
}

// ContainsBlob reports whether the normalized SHA-256 identifies a member file.
func (m Manifest) ContainsBlob(sha256 string) bool {
	for _, e := range m.Entries {
		if e.SHA256 == sha256 {
			return true
		}
	}
	return false
}
