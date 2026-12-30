package deploy

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	envFile = "deployment.env"
	idFile  = "deployment.id"
)

// The env file is the commit point. Reject partial restores and manual edits
// before Compose can consume a mix of generations. This is not a signature.
type config map[string]string

func (c config) encode() []byte {
	var b bytes.Buffer
	for _, key := range slices.Sorted(maps.Keys(c)) {
		value := c[key]
		if key == "SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD" {
			value = "'" + value + "'"
		}
		fmt.Fprintf(&b, "%s=%s\n", key, value)
	}
	fmt.Fprintf(&b, "# sha256:%x\n", sha256.Sum256(b.Bytes()))
	return b.Bytes()
}

func load(dir string) (config, error) {
	id, err := readFile(filepath.Join(dir, idFile))
	if err != nil {
		return nil, errors.New("missing deployment.id: restore the original configuration directory before using existing volumes")
	}
	data, err := readFile(filepath.Join(dir, envFile))
	if err != nil {
		return nil, errors.New("missing deployment.env: restore the matching backup; do not initialize over existing volumes")
	}
	c := config{}
	for line := range strings.SplitSeq(string(data), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			if key == "SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD" {
				value = strings.Trim(value, "'")
			}
			c[key] = value
		}
	}
	if !bytes.Equal(c.encode(), data) || string(id) != c["COMPOSE_PROJECT_NAME"]+"\n" {
		return nil, errors.New("configuration damaged or identity mismatch: restore matching deployment.id and deployment.env")
	}
	return c, nil
}

func readFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("expected a regular file of at most 1 MiB")
	}
	return os.ReadFile(path)
}

func publish(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func fresh(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 1 && entries[0].Name() == ".writer"
}

func replace(dir string, previous []byte, c config) error {
	if err := publish(dir, envFile+".bak", previous); err != nil {
		return fmt.Errorf("cannot back up configuration: %w", err)
	}
	return publish(dir, envFile, c.encode())
}
