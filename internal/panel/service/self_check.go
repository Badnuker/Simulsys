package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/jsonschema"
)

// The submission grants access to this frozen paper, not to the author's
// current draft or private scoring rules. Use the solve projection even for staff.
func (s *SubmissionService) applySelfCheck(ctx context.Context, revisionID uuid.UUID, report *gradereport.GradeReport) error {
	rev, err := s.problems.GetRevision(ctx, revisionID)
	if err != nil {
		return err
	}
	_, manifest, err := s.pluginSvc.GetByIDVersion(ctx, rev.PluginID, rev.PluginVersion)
	if err != nil {
		return err
	}
	public, err := jsonschema.ProjectStudentVisible(manifest.ProblemConfigSchema, rev.ProblemConfigJSON)
	if err != nil {
		return err
	}
	var cfg struct {
		ShowReference bool `json:"show_reference_in_practice"`
		Grading       struct {
			ReferenceAnswerMD string `json:"reference_answer_md"`
		} `json:"manual_grading"`
	}
	if err := json.Unmarshal(rev.ProblemConfigJSON, &cfg); err != nil {
		return err
	}
	report.SelfCheck = &gradereport.SelfCheckFeedback{StatementMD: rev.StatementMD, PublicProblemConfig: public}
	switch {
	case strings.TrimSpace(cfg.Grading.ReferenceAnswerMD) == "":
		report.SelfCheck.ReferenceStatus = "missing"
	case !cfg.ShowReference:
		report.SelfCheck.ReferenceStatus = "withheld"
	default:
		report.SelfCheck.ReferenceStatus = "visible"
		report.ReferenceAnswerMD = cfg.Grading.ReferenceAnswerMD
	}
	return nil
}
