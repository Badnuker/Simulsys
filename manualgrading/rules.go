// Package manualgrading defines the opt-in, plugin-independent manual grading
// contract shared by problem validation and review of frozen revisions.
package manualgrading

import "math"

const (
	Holistic = "holistic"
	Analytic = "analytic"
)

type Rules struct {
	Mode              string  `json:"mode"`
	MaxPoints         float64 `json:"max_points,omitempty"`
	Rubric            []Item  `json:"rubric,omitempty"`
	ReferenceAnswerMD string  `json:"reference_answer_md,omitempty"`
	GradingNotesMD    string  `json:"grading_notes_md,omitempty"`
}

type Item struct {
	ID             string  `json:"id"`
	Label          string  `json:"label"`
	MaxPoints      float64 `json:"max_points"`
	GradingNotesMD string  `json:"grading_notes_md,omitempty"`
	LevelsEnabled  bool    `json:"levels_enabled,omitempty"`
	Levels         []Level `json:"levels,omitempty"`
}

type Level struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Score      *float64 `json:"score"`
	CriteriaMD string   `json:"criteria_md,omitempty"`
}

// Active keeps inactive draft settings out of validation, grading and reports.
func (r Rules) Active() Rules {
	if r.Mode != Analytic {
		r.Rubric = nil
	}
	copied := false
	for i, item := range r.Rubric {
		if !item.LevelsEnabled && item.Levels != nil {
			if !copied {
				r.Rubric = append([]Item(nil), r.Rubric...)
				copied = true
			}
			r.Rubric[i].Levels = nil
		}
	}
	if r.Mode != Holistic {
		r.MaxPoints = 0
	}
	return r
}

// ValidPoints rejects fractional cents without rounding a submitted mark.
func ValidPoints(value float64) bool {
	return value >= 0 && !math.IsInf(value, 0) && math.Round(value*100)/100 == value
}
