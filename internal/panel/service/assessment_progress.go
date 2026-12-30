package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"simulsys/answerfiles"
	"simulsys/answertext"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

// A zero count is a submitted but incomplete item. Unsubmitted items are absent.
type AssessmentProgress struct {
	AttemptID uuid.UUID         `json:"attempt_id"`
	Answered  map[uuid.UUID]int `json:"answered"`
}

func (s *AssessmentService) MyProgress(ctx context.Context, actor *auth.Principal, id uuid.UUID) (AssessmentProgress, error) {
	var result AssessmentProgress
	if actor == nil || actor.User.GlobalRole != rbac.RoleStudent || !actor.AllowsScope(rbac.ScopeAssessmentsRead) || !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return result, ErrForbidden
	}
	a, err := s.assessments.Get(ctx, id)
	if err != nil {
		return result, assessmentError(err)
	}
	admitted, err := s.admitted(ctx, nil, actor, a)
	if err != nil {
		return result, err
	}
	if !admitted {
		return result, ErrForbidden
	}
	attempt, err := s.assessments.GetAttempt(ctx, id, actor.User.ID)
	if err != nil {
		return result, assessmentError(err)
	}
	parts, err := s.assessments.LatestAnswerParts(ctx, attempt)
	if err != nil {
		return result, err
	}
	result.AttemptID = attempt.ID
	result.Answered = make(map[uuid.UUID]int)
	for _, part := range parts {
		complete, err := answerComplete(part)
		if err != nil {
			return AssessmentProgress{}, err
		}
		count := result.Answered[part.ItemID]
		if complete {
			count++
		}
		result.Answered[part.ItemID] = count
	}
	return result, nil
}

// Mirror the live answer sheet: all blanks and required materials must be
// present, but correctness and evaluation status never affect completeness.
func answerComplete(part store.AssessmentAnswerPart) (bool, error) {
	if part.Content == nil && !part.Attached {
		return false, nil
	}
	if part.AnswerText {
		return textAnswerComplete(part)
	}
	var answer map[string]any
	if err := json.Unmarshal(part.Content, &answer); err != nil {
		return false, err
	}
	switch part.Widget {
	case "code_editor":
		return filledText(answer[part.CodeField]), nil
	case "markdown_editor":
		return filledText(answer["text"]), nil
	case "form":
		if part.Layout == "objective_item" || part.Layout == "item_cards" {
			return objectiveAnswerComplete(part.Config, answer)
		}
	}
	for _, value := range answer {
		switch v := value.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return true, nil
			}
		case []any:
			if len(v) > 0 {
				return true, nil
			}
		case map[string]any:
			if len(v) > 0 {
				return true, nil
			}
		case bool, float64:
			return true, nil
		}
	}
	return false, nil
}

func filledText(value any) bool {
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) != ""
}

func objectiveAnswerComplete(raw []byte, answer map[string]any) (bool, error) {
	var config struct {
		Kind   string `json:"kind"`
		Blanks []struct {
			ID string `json:"blank_id"`
		} `json:"blanks"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return false, err
	}
	switch config.Kind {
	case "single_choice":
		return filledText(answer["selected_option_id"]), nil
	case "multi_choice":
		ids, _ := answer["selected_option_ids"].([]any)
		return len(ids) > 0, nil
	case "true_false":
		_, ok := answer["boolean_answer"].(bool)
		return ok, nil
	case "fill_blank":
		values, _ := answer["blank_answers"].(map[string]any)
		for _, blank := range config.Blanks {
			if !filledText(values[blank.ID]) {
				return false, nil
			}
		}
		return len(config.Blanks) > 0, nil
	}
	return false, nil
}

func textAnswerComplete(part store.AssessmentAnswerPart) (bool, error) {
	type fileRules = answerfiles.Rules
	var config struct {
		fileRules
		answertext.Rules
	}
	if err := json.Unmarshal(part.Config, &config); err != nil {
		return false, err
	}
	if config.AnswerMode == "file" {
		return part.Attached, nil
	}
	var content answertext.Content
	if err := json.Unmarshal(part.Content, &content); err != nil {
		return false, err
	}
	words := config.Count(content.Text)
	online := words > 0 || len(content.InlineImages) > 0
	return (!online || config.Issue(words) == "") && config.RequirementIssue(online, part.Attached) == "", nil
}
