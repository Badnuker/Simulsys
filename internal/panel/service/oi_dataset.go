package service

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"simulsys/internal/panel/blobstore"
	"simulsys/oicases"
)

const oiCodingPluginID = "plugin.oi_coding"

// Only the declarative file bindings matter here. Judge Node still validates
// the full configuration, scoring, checker and interactor at publish time.
type oiCaseGroup struct {
	Cases []struct {
		ID     string `json:"id"`
		Input  string `json:"input"`
		Output string `json:"output"`
	} `json:"cases"`
}

func oiCaseGroups(raw []byte) ([]oiCaseGroup, error) {
	var layout struct {
		oiCaseGroup
		Subtasks []oiCaseGroup `json:"subtasks"`
	}
	if err := json.Unmarshal(raw, &layout); err != nil {
		return nil, fmt.Errorf("%w: invalid OI case layout: %v", ErrInvalidInput, err)
	}
	if len(layout.Cases) != 0 {
		if len(layout.Subtasks) != 0 {
			return nil, fmt.Errorf("%w: specify either cases or subtasks", ErrInvalidInput)
		}
		return []oiCaseGroup{layout.oiCaseGroup}, nil
	}
	return layout.Subtasks, nil
}

func validateOIPaths(paths []string) error {
	if err := oicases.ValidatePaths(paths); err != nil {
		return fmt.Errorf("%w: %v", blobstore.ErrInvalidArchive, err)
	}
	return nil
}

func validateOICaseBindings(config []byte, sources []int) error {
	groups, err := oiCaseGroups(config)
	if err != nil {
		return err
	}
	n := 0
	for _, group := range groups {
		for _, row := range group.Cases {
			n++
			id := strconv.Itoa(n)
			input, output := oicases.Paths(n)
			if row.ID != id || row.Input != input || row.Output != output {
				return fmt.Errorf("%w: case %d requires id %q, cases/%d.in and cases/%d.out", ErrInvalidInput, n, id, n, n)
			}
		}
	}
	if sources != nil && n != len(sources) {
		return fmt.Errorf("%w: dataset_case_sources must have one entry per configured case", ErrInvalidInput)
	}
	return nil
}

// Read every source from the original manifest, never from the destination.
// Consuming each source exactly once also catches duplicates, even on swaps.
func remapOICases(original map[string]blobstore.DatasetManifestEntry, sources []int) (map[string]blobstore.DatasetManifestEntry, error) {
	next := make(map[string]blobstore.DatasetManifestEntry, len(original))
	for name, entry := range original {
		if !strings.HasPrefix(name, "cases/") {
			next[name] = entry
		}
	}
	for i, source := range sources {
		if source == 0 {
			// Both files must come from the uploads, even if this number existed before.
			continue
		}
		if source < 0 {
			return nil, fmt.Errorf("%w: dataset_case_sources[%d] cannot be negative", ErrInvalidInput, i)
		}
		fromIn, fromOut := oicases.Paths(source)
		toIn, toOut := oicases.Paths(i + 1)
		for _, move := range [][2]string{{fromIn, toIn}, {fromOut, toOut}} {
			entry, ok := original[move[0]]
			if !ok {
				return nil, fmt.Errorf("%w: case source %d is missing or repeated", ErrInvalidInput, source)
			}
			next[move[1]] = entry
			delete(original, move[0])
		}
	}
	return next, nil
}

func validateOIResult(paths []string, sources []int) error {
	if err := validateOIPaths(paths); err != nil {
		return err
	}
	if sources != nil {
		// ValidatePaths already guarantees complete, contiguous pairs. An exact
		// count excludes both missing fresh pairs and extra unconfigured uploads.
		count := 0
		for _, name := range paths {
			if strings.HasPrefix(name, "cases/") {
				count++
			}
		}
		if count != 2*len(sources) {
			return fmt.Errorf("%w: expected exactly %d case pairs after remapping", ErrInvalidInput, len(sources))
		}
	}
	return nil
}

func exportOIDescriptor(config []byte, manifest blobstore.DatasetManifest) ([]byte, error) {
	paths := make([]string, 0, len(manifest.Entries))
	pairs := 0
	for _, file := range manifest.Entries {
		paths = append(paths, file.Path)
		if strings.HasPrefix(file.Path, "cases/") && strings.HasSuffix(file.Path, ".in") {
			pairs++
		}
	}
	if err := validateOIPaths(paths); err != nil {
		return nil, err
	}
	if err := validateOICaseBindings(config, nil); err != nil {
		return nil, err
	}
	descriptor, err := oicases.Describe(config, pairs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return descriptor, nil
}

func importOICaseBindings(staged *blobstore.StagedDataset, config []byte) (json.RawMessage, error) {
	data := staged.ControlFile()
	if data == nil {
		return nil, fmt.Errorf("%w: missing root %s", blobstore.ErrInvalidArchive, oicases.DescriptorPath)
	}
	paths := staged.Paths()
	if err := validateOIPaths(paths); err != nil {
		return nil, err
	}
	count := 0
	for _, name := range paths {
		if strings.HasPrefix(name, "cases/") {
			count++
		}
	}
	layout, err := oicases.ParseDescriptor(data, count/2)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", blobstore.ErrInvalidArchive, err)
	}
	var next map[string]json.RawMessage
	if err := json.Unmarshal(config, &next); err != nil {
		return nil, err
	}
	if next == nil {
		next = make(map[string]json.RawMessage)
	}
	delete(next, "cases")
	delete(next, "subtasks")
	for key, value := range layout {
		next[key] = value
	}
	return json.Marshal(next)
}
