package app_test

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"simulsys/answerfiles"
	"simulsys/answertext"
	v1 "simulsys/gen/proto/simulsys/v1"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/plugins/subjective"
	"simulsys/internal/shared/gradereport"
	"simulsys/manualgrading"
)

func readSubjectiveExamples(t *testing.T, file string, dst any) {
	t.Helper()
	raw, err := os.ReadFile("../../../testdata/subjective/" + file + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatal(err)
	}
}

type contractFile struct {
	Name string
	Size int64
}

// Exercise the same preflight as an assessment, after the Panel has authorized
// the uploaded image receipts and file metadata. No file contents go to the node.
func subjectivePreflight(t *testing.T, config map[string]any, content answertext.Content, files []contractFile) *gradereport.GradeReport {
	t.Helper()
	config["manual_grading"] = manualgrading.Rules{Mode: manualgrading.Holistic, MaxPoints: 10}
	rules, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var attachments []service.AnswerAttachment
	for _, file := range files {
		attachments = append(attachments, service.AnswerAttachment{Name: file.Name, SizeBytes: file.Size, SHA256: strings.Repeat("a", 64), Kind: "blob"})
	}
	payload, err := json.Marshal(map[string]any{"schema_version": "1.0", "content": content, "attachments": attachments})
	if err != nil {
		t.Fatal(err)
	}
	result, err := subjective.New().EvaluateSingleShot(t.Context(), &v1.EvaluateSingleShotRequest{ProblemConfigJson: rules, AnswerPayloadJson: payload})
	if err != nil || result.GetError() != nil {
		t.Fatalf("preflight: %v, %v", result, err)
	}
	report, err := gradereport.ValidateAutoOutput(result.GetCompletionMode(), result.GetGradeReportJson())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func expectSubjectiveState(t *testing.T, report *gradereport.GradeReport, state string) {
	t.Helper()
	if state == "blank" {
		if report.NormalizedScore == nil || *report.NormalizedScore != 0 || report.Verdict == nil || *report.Verdict != gradereport.VerdictWrongAnswer {
			t.Fatalf("blank answer should receive an automatic zero: %+v", report)
		}
		return
	}
	if report.NormalizedScore != nil || report.Verdict != nil {
		t.Fatalf("%s answer should await review: %+v", state, report)
	}
	got := "complete"
	for _, stage := range report.Stages {
		for _, check := range stage.CaseRuns {
			if check.Verdict == gradereport.VerdictWrongAnswer && check.Note != "" {
				got = "partial"
			}
		}
	}
	if got != state {
		t.Fatalf("got %s, want %s: %+v", got, state, report.Stages)
	}
}

func TestSubjectiveContractAnswerCount(t *testing.T) {
	var cases []struct {
		Name, Template, Text string
		Words                int
	}
	readSubjectiveExamples(t, "answer-count", &cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			config := map[string]any{"answer_mode": "online", "answer_template_md": tc.Template}
			report := subjectivePreflight(t, config, answertext.Content{Text: tc.Text}, nil)
			if got := report.Metrics["word_count"]; got != float64(tc.Words) {
				t.Errorf("word count = %v, want %d", got, tc.Words)
			}
			if tc.Words == 0 {
				expectSubjectiveState(t, report, "blank")
			} else {
				expectSubjectiveState(t, report, "complete")
			}
		})
	}
}

func TestSubjectiveContractCompleteness(t *testing.T) {
	var cases []struct {
		Name, State string
		Config      map[string]any
		Attached    bool
		answertext.Content
	}
	readSubjectiveExamples(t, "answer-completeness", &cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var files []contractFile
			if tc.Attached {
				files = []contractFile{{Name: "proof.pdf", Size: 12}}
			}
			report := subjectivePreflight(t, tc.Config, tc.Content, files)
			expectSubjectiveState(t, report, tc.State)
		})
	}
}

func TestSubjectiveContractAttachments(t *testing.T) {
	var examples struct {
		Platform answerfiles.Limits
		Limits   []struct {
			Name         string
			Config       answerfiles.Rules
			Platform     *answerfiles.Limits
			Effective    *answerfiles.Limits
			InvalidField string `json:"invalid_field"`
		}
		Uploads []struct {
			Name     string
			Config   map[string]any
			Files    []contractFile
			Accepted bool
		}
	}
	readSubjectiveExamples(t, "attachment-policy", &examples)
	for _, tc := range examples.Limits {
		t.Run(tc.Name, func(t *testing.T) {
			platform := examples.Platform
			if tc.Platform != nil {
				platform = *tc.Platform
			}
			tc.Config.AnswerMode = "file"
			if got := strings.TrimPrefix(tc.Config.InvalidField(&platform), "/"); got != tc.InvalidField {
				t.Errorf("invalid field = %q, want %q", got, tc.InvalidField)
			}
			if tc.Effective != nil {
				if got := tc.Config.Effective(platform); got != *tc.Effective {
					t.Errorf("effective limits = %+v, want %+v", got, *tc.Effective)
				}
			}
		})
	}
	for _, tc := range examples.Uploads {
		t.Run(tc.Name, func(t *testing.T) {
			tc.Config["answer_mode"] = "file"
			report := subjectivePreflight(t, tc.Config, answertext.Content{}, tc.Files)
			for _, stage := range report.Stages {
				for _, check := range stage.CaseRuns {
					if check.CaseID == "attachments" {
						if (check.Verdict == gradereport.VerdictAccepted) != tc.Accepted {
							t.Fatalf("want accepted=%t: %+v", tc.Accepted, check)
						}
						return
					}
				}
			}
			t.Fatalf("missing attachment preflight: %+v", report.Stages)
		})
	}
}

func TestSubjectiveContractScoring(t *testing.T) {
	var cases []struct {
		Name    string
		Maximum float64
		Score   *float64
		Items   []float64
		Scores  []*float64
		Rate    float64
		Points  float64
		Earned  *float64
	}
	readSubjectiveExamples(t, "scoring", &cases)
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback"})
	path := "/api/v1/assessments/" + aid
	problems := make(map[string]string)
	items := make([]string, len(cases))
	reviews := make([]service.ReviewInput, len(cases))
	for i, tc := range cases {
		grading := manualgrading.Rules{Mode: manualgrading.Holistic, MaxPoints: tc.Maximum}
		review := service.ReviewInput{Kind: store.ReviewKindInitial, Score: tc.Score}
		if tc.Items != nil {
			grading.Mode = manualgrading.Analytic
			review.NormalizedScore = &tc.Rate
			for j, maximum := range tc.Items {
				id := "step" + strconv.Itoa(j+1)
				grading.Rubric = append(grading.Rubric, manualgrading.Item{ID: id, Label: id, MaxPoints: maximum})
				review.ScoreItemScores = append(review.ScoreItemScores, service.ReviewScoreInput{ScoreItemID: id, Score: tc.Scores[j], MaxScore: maximum})
			}
		}
		raw, err := json.Marshal(map[string]any{"answer_mode": "online", "manual_grading": grading})
		if err != nil {
			t.Fatal(err)
		}
		config := string(raw)
		if problems[config] == "" {
			problems[config] = createSubjectiveProblem(t, e, config)
			e.publish(t, e.inst2, problems[config])
		}
		items[i] = path + "/items/" + e.mountItem(t, e.inst1, aid, problems[config], tc.Points, nil)
		reviews[i] = review
	}
	startAssessment(t, e.stuA, path)
	for i, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			result := submitSubjective(t, e.stuA, items[i], "My proof")
			waitForEvaluationStatus(t, e.inst1, result, "AwaitingReview")
			url := "/api/v1/evaluations/" + result.Evaluation.ID.String() + "/reviews"
			resp := e.inst1.DoJSON(t, http.MethodPost, url, reviews[i])
			if tc.Earned == nil {
				responseJSON(t, resp, http.StatusBadRequest, nil)
				return
			}
			responseJSON(t, resp, http.StatusCreated, nil)
			sub := getAssessmentSubmission(t, e.stuA, result.Submission.ID.String())
			if sub.EffectiveNormalizedScore == nil || math.Abs(*sub.EffectiveNormalizedScore-tc.Rate) > 1e-12 || sub.EffectivePoints == nil || math.Abs(*sub.EffectivePoints-*tc.Earned) > 1e-12 {
				t.Fatalf("want rate %v, points %v, got %+v", tc.Rate, *tc.Earned, sub)
			}
		})
	}
}
