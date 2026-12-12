package oicases

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode/utf8"
)

const DescriptorPath = "dataset.json"
const DescriptorLimit = 1 << 20

type flatScore struct {
	Points     float64 `json:"points"`
	Visibility string  `json:"visibility,omitempty"`
}

type subtaskScore struct {
	ID             string   `json:"id"`
	Label          string   `json:"label,omitempty"`
	Points         float64  `json:"points"`
	Count          int      `json:"count"`
	Visibility     string   `json:"visibility,omitempty"`
	ScoringMode    string   `json:"scoring_mode,omitempty"`
	DependsOn      []string `json:"depends_on,omitempty"`
	FailFast       bool     `json:"fail_fast,omitempty"`
	CaseVisibility []string `json:"case_visibility,omitempty"`
}

type binding struct {
	ID         string `json:"id"`
	Input      string `json:"input"`
	Output     string `json:"output"`
	Visibility string `json:"visibility,omitempty"`
}

func bind(n int, visibility string) binding {
	input, output := Paths(n)
	if visibility == "" {
		visibility = "hidden"
	}
	return binding{ID: fmt.Sprint(n), Input: input, Output: output, Visibility: visibility}
}

// Describe projects saved scoring settings into a reimportable descriptor.
func Describe(config []byte, pairCount int) ([]byte, error) {
	var draft struct {
		Cases    []flatScore `json:"cases"`
		Subtasks []struct {
			subtaskScore
			Cases []binding `json:"cases"`
		} `json:"subtasks"`
	}
	if err := json.Unmarshal(config, &draft); err != nil {
		return nil, err
	}
	layout := make(map[string]any, 1)
	if len(draft.Cases) > 0 {
		for i := range draft.Cases {
			row := &draft.Cases[i]
			if row.Points == 0 {
				row.Points = 1
			}
			if row.Visibility == "" {
				row.Visibility = "public"
			}
		}
		layout["cases"] = draft.Cases
	}
	if len(draft.Subtasks) > 0 {
		groups := make([]subtaskScore, len(draft.Subtasks))
		for i, group := range draft.Subtasks {
			score := group.subtaskScore
			score.Count = len(group.Cases)
			if score.Visibility == "" {
				score.Visibility = "public"
			}
			score.CaseVisibility = nil
			for j, row := range group.Cases {
				if row.Visibility == "" || row.Visibility == score.Visibility {
					continue
				}
				if score.CaseVisibility == nil {
					score.CaseVisibility = make([]string, score.Count)
				}
				score.CaseVisibility[j] = row.Visibility
			}
			groups[i] = score
		}
		layout["subtasks"] = groups
	}
	raw, err := json.Marshal(layout)
	if err != nil {
		return nil, err
	}
	if _, err := ParseDescriptor(raw, pairCount); err != nil {
		return nil, err
	}
	return raw, nil
}

// ParseDescriptor translates the import-only descriptor into the two mutually
// exclusive Problem Draft fields. The validated manifest supplies the pair count.
func ParseDescriptor(data []byte, pairCount int) (map[string]json.RawMessage, error) {
	if len(data) > DescriptorLimit || !utf8.Valid(data) {
		return nil, fmt.Errorf("dataset.json must be UTF-8 and at most 1 MiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := checkJSON(decoder); err != nil {
		return nil, fmt.Errorf("dataset.json: %w", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("dataset.json must contain exactly one JSON object")
	}
	var layout struct {
		Cases    []flatScore    `json:"cases"`
		Subtasks []subtaskScore `json:"subtasks"`
	}
	decoder = json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&layout); err != nil {
		return nil, fmt.Errorf("dataset.json: %w", err)
	}
	if (layout.Cases == nil) == (layout.Subtasks == nil) || pairCount < 1 {
		return nil, fmt.Errorf("dataset.json requires exactly one nonempty cases or subtasks array and at least one file pair")
	}
	if layout.Cases != nil {
		if len(layout.Cases) != pairCount {
			return nil, fmt.Errorf("dataset.json: expected %d cases to match the file pairs", pairCount)
		}
		rows := make([]struct {
			binding
			Points float64 `json:"points"`
		}, pairCount)
		var total float64
		for i, row := range layout.Cases {
			total += row.Points
			if row.Points <= 0 || math.IsInf(total, 0) || !validVisibility(row.Visibility) {
				return nil, fmt.Errorf("dataset.json: invalid points or visibility in cases[%d]", i)
			}
			rows[i].binding, rows[i].Points = bind(i+1, row.Visibility), row.Points
		}
		return encodeLayout("cases", rows)
	}
	rows := make([]map[string]any, len(layout.Subtasks))
	ids := make(map[string]int, len(rows))
	position := 0
	var total float64
	for i, group := range layout.Subtasks {
		total += group.Points
		if group.ID == "" || strings.TrimSpace(group.ID) != group.ID || group.Points <= 0 || math.IsInf(total, 0) || group.Count < 1 || group.Count > pairCount-position || !validVisibility(group.Visibility) || (group.ScoringMode != "" && group.ScoringMode != "min" && group.ScoringMode != "sum") {
			return nil, fmt.Errorf("dataset.json: invalid id, points, count, visibility or scoring_mode in subtasks[%d]", i)
		}
		if _, exists := ids[group.ID]; exists {
			return nil, fmt.Errorf("dataset.json: duplicate subtask id %q", group.ID)
		}
		ids[group.ID] = i
		if group.CaseVisibility != nil && len(group.CaseVisibility) != group.Count {
			return nil, fmt.Errorf("dataset.json: case_visibility must contain %d entries for %q", group.Count, group.ID)
		}
		cases := make([]binding, group.Count)
		for j := range cases {
			position++
			visibility := group.Visibility
			if group.CaseVisibility != nil && group.CaseVisibility[j] != "" {
				visibility = group.CaseVisibility[j]
			}
			if !validVisibility(visibility) {
				return nil, fmt.Errorf("dataset.json: invalid case_visibility in subtask %q", group.ID)
			}
			cases[j] = bind(position, visibility)
		}
		mode := group.ScoringMode
		if mode == "" {
			mode = "min"
		}
		visibility := group.Visibility
		if visibility == "" {
			visibility = "hidden"
		}
		row := map[string]any{"id": group.ID, "points": group.Points, "cases": cases, "scoring_mode": mode, "visibility": visibility}
		if group.Label != "" {
			row["label"] = group.Label
		}
		if group.FailFast {
			row["fail_fast"] = true
		}
		if len(group.DependsOn) > 0 {
			row["depends_on"] = group.DependsOn
		}
		rows[i] = row
	}
	if position != pairCount {
		return nil, fmt.Errorf("dataset.json: subtask counts must add up to %d file pairs", pairCount)
	}
	state := make([]uint8, len(rows))
	var visit func(int) error
	visit = func(i int) error {
		g := layout.Subtasks[i]
		if state[i] == 1 {
			return fmt.Errorf("dataset.json: subtask dependency cycle at %q", g.ID)
		}
		if state[i] == 2 {
			return nil
		}
		state[i] = 1
		seen := make(map[string]bool, len(g.DependsOn))
		for _, dep := range g.DependsOn {
			index, ok := ids[dep]
			if !ok || seen[dep] {
				return fmt.Errorf("dataset.json: invalid or repeated dependency %q for %q", dep, g.ID)
			}
			seen[dep] = true
			if err := visit(index); err != nil {
				return err
			}
		}
		state[i] = 2
		return nil
	}
	for i := range rows {
		if err := visit(i); err != nil {
			return nil, err
		}
	}
	return encodeLayout("subtasks", rows)
}

func validVisibility(s string) bool {
	return s == "" || s == "public" || s == "hidden" || s == "after_close"
}

func encodeLayout(key string, rows any) (map[string]json.RawMessage, error) {
	encoded, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	return map[string]json.RawMessage{key: encoded}, nil
}

// encoding/json otherwise silently overwrites duplicate keys and treats null as zero.
func checkJSON(d *json.Decoder) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch token {
	case nil:
		return fmt.Errorf("null is not supported")
	case json.Delim('{'):
		seen := make(map[string]bool)
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name := key.(string)
			if name != strings.ToLower(name) || seen[name] {
				return fmt.Errorf("invalid or duplicate field %q", name)
			}
			seen[name] = true
			if err := checkJSON(d); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('['):
		for d.More() {
			if err := checkJSON(d); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}
