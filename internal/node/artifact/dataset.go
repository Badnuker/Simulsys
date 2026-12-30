package artifact

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"simulsys/internal/node/fsguard"
)

// A cache entry is pinned from acquisition until the plugin releases the view.
// Only the creator writes files. Waiters never observe a partial dataset.
type datasetView struct {
	ready chan struct{}
	dir   string
	size  int64
	pins  int
	used  uint64
}

type datasetCache struct {
	mu    sync.Mutex
	views map[string]*datasetView
	bytes int64
	tick  uint64
}

// AcquireDataset returns a read-only view of a remote Dataset Manifest. Call
// release when the plugin and all broker operations have finished using it.
func (m *Manager) AcquireDataset(ctx context.Context, workDir, digest, baseURL, token string) (string, func(), error) {
	if baseURL == "" || token == "" || !sha256HexRe.MatchString(digest) {
		return "", nil, fmt.Errorf("%w: missing dataset grant or invalid digest", ErrTransferFailed)
	}
	c := &m.datasets
	for {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		c.mu.Lock()
		if c.views == nil {
			c.views = make(map[string]*datasetView)
		}
		v := c.views[digest]
		if v != nil && v.ready != nil {
			ready := v.ready
			c.mu.Unlock()
			select {
			case <-ready:
				// A canceled producer loses its scoped grant. A waiter still
				// has its own grant and may become the next producer.
				continue
			case <-ctx.Done():
				return "", nil, ctx.Err()
			}
		}
		if v == nil {
			v = &datasetView{ready: make(chan struct{}), pins: 1}
			c.views[digest] = v
			c.mu.Unlock()
			m.recordCacheMiss()
			dir, size, err := m.fetchDataset(ctx, workDir, strings.TrimRight(baseURL, "/")+"/data/v1/datasets/"+digest, digest, token)
			c.mu.Lock()
			close(v.ready)
			v.ready = nil
			if err != nil {
				delete(c.views, digest)
				c.mu.Unlock()
				return "", nil, err
			}
			v.dir, v.size = dir, size
			c.bytes += size
			c.mu.Unlock()
		} else {
			v.pins++
			c.mu.Unlock()
			m.recordCacheHit()
		}
		return v.dir, func() { c.release(v) }, nil
	}
}

func (c *datasetCache) release(v *datasetView) {
	c.mu.Lock()
	if v != nil {
		v.pins--
		c.tick++
		v.used = c.tick
		if c.bytes <= 2<<30 && len(c.views) <= 32 {
			c.mu.Unlock()
			return
		}
	}
	var evicted []string
	for v == nil || c.bytes > 1<<30 || len(c.views) > 24 {
		var oldest *datasetView
		var key string
		for digest, candidate := range c.views {
			if candidate.pins == 0 && (oldest == nil || candidate.used < oldest.used) {
				key, oldest = digest, candidate
			}
		}
		if oldest == nil {
			break
		}
		delete(c.views, key)
		c.bytes -= oldest.size
		evicted = append(evicted, oldest.dir)
	}
	c.mu.Unlock()
	for _, dir := range evicted {
		_ = RemoveTree(dir)
	}
}

// DropIdleDatasets discards downloaded views after draining the node.
func (m *Manager) DropIdleDatasets() { m.datasets.release(nil) }

func (m *Manager) fetchDataset(ctx context.Context, workDir, endpoint, digest, token string) (string, int64, error) {
	dir, err := os.MkdirTemp(workDir, "dataset-")
	if err != nil {
		return "", 0, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = RemoveTree(dir)
		}
	}()
	manifest, err := m.downloadBlobHTTP(ctx, endpoint+"/manifest", token, dir, digest, -1, 32<<20)
	if err != nil {
		return "", 0, err
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return "", 0, err
	}
	if err := os.Remove(manifest); err != nil {
		return "", 0, err
	}
	var spec struct {
		Version int `json:"format_version"`
		Entries []struct {
			Path, SHA256, Mode string
			Size               int64
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil || spec.Version != 1 || spec.Entries == nil || len(spec.Entries) > m.unpackLimits.MaxFiles {
		return "", 0, fmt.Errorf("%w: invalid dataset manifest", ErrInvalidArchive)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", 0, err
	}
	defer root.Close()
	var total int64
	for _, entry := range spec.Entries {
		name, err := fsguard.ValidateRelPath(entry.Path, false)
		if err != nil || name != entry.Path || !sha256HexRe.MatchString(entry.SHA256) || (entry.Mode != "0644" && entry.Mode != "0755") {
			return "", 0, fmt.Errorf("%w: invalid dataset entry", ErrInvalidArchive)
		}
		if entry.Size < 0 || entry.Size > m.unpackLimits.MaxTotalBytes-total {
			return "", 0, ErrQuotaExceeded
		}
		total += entry.Size
		if parent := filepath.Dir(name); parent != "." {
			if err := fsguard.MkdirAllConfined(root, filepath.ToSlash(parent), 0o755); err != nil {
				return "", 0, err
			}
		}
		if _, err := root.Lstat(name); !os.IsNotExist(err) {
			return "", 0, fmt.Errorf("%w: colliding dataset path", ErrInvalidPath)
		}
		file, err := m.downloadBlobHTTP(ctx, endpoint+"/blobs/"+entry.SHA256, token, dir, entry.SHA256, entry.Size, max(1, entry.Size))
		if err != nil {
			return "", 0, err
		}
		if entry.Mode == "0755" {
			if err := os.Chmod(file, 0o755); err != nil {
				return "", 0, err
			}
		}
		if err := root.Rename(filepath.Base(file), name); err != nil {
			return "", 0, err
		}
	}
	if err := MakeTreeReadOnly(dir); err != nil {
		return "", 0, err
	}
	complete = true
	return dir, total, nil
}
