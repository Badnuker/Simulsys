package app_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"simulsys/internal/testkit"
)

func TestHome_PersonalDeadlines(t *testing.T) {
	e := newAssessEnv(t, true)
	problem, _ := e.publishObjective(t, e.inst1, "private", validObjectiveDraftConfig("4"))
	now := e.h.Clock.Now()
	const base = "/api/v1/assessments/"
	create := func(title, mode string, end time.Duration, duration any, assign bool) string {
		t.Helper()
		id := e.createAssessment(t, e.inst1, map[string]any{
			"title": title, "access_mode": mode, "ends_at": now.Add(end), "duration_seconds": duration,
		})
		e.mountItem(t, e.inst1, id, problem, 10, nil)
		if assign && assessmentStatus(t, e.inst1, http.MethodPost, base+id+"/members", map[string]any{
			"user_id": e.ids["stua"], "role": "participant",
		}) != http.StatusCreated {
			t.Fatal("assign participant")
		}
		return id
	}
	create("Only visible", "public", time.Minute, nil, false)
	create("Assigned", "roster_only", 3*time.Minute, nil, true)
	roster := create("Roster", "roster_only", 2*time.Minute, nil, true)
	startAssessment(t, e.stuA, base+roster)
	exam := create("Exam", "public", time.Hour, 300, false)
	deadline := startAssessment(t, e.stuA, base+exam)
	quiz := create("Quiz", "public", 40*time.Minute, 240, false)
	startAssessment(t, e.stuA, base+quiz)

	check := func(c *testkit.CookieClient, want ...string) {
		t.Helper()
		var data struct {
			Assessments []struct {
				Title    string    `json:"title"`
				Deadline time.Time `json:"deadline"`
			} `json:"assessments"`
		}
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/home/assessments", nil), http.StatusOK, &data)
		var titles []string
		for _, task := range data.Assessments {
			titles = append(titles, task.Title)
			if task.Title == "Exam" && !task.Deadline.Equal(deadline) {
				t.Fatalf("expected personal deadline %s, got %s", deadline, task.Deadline)
			}
		}
		if !slices.Equal(titles, want) {
			t.Fatalf("pending assessments = %v, want %v", titles, want)
		}
	}
	check(e.stuA, "Quiz", "Exam", "Roster", "Assigned")
	check(e.stuB)
	check(e.admin)
	if assessmentStatus(t, e.inst1, http.MethodDelete, base+roster+"/members/"+e.ids["stua"]+"?role=participant", nil) != http.StatusNoContent {
		t.Fatal("revoke participant")
	}
	if assessmentStatus(t, e.inst1, http.MethodPost, base+quiz+"/close", nil) != http.StatusNoContent {
		t.Fatal("close quiz")
	}
	check(e.stuA, "Exam", "Assigned")
	e.h.Clock.Advance(5 * time.Minute)
	check(e.stuA)

	// Hand-in currently submits each item separately. One answer does not finish the paper.
	paper := e.createAssessment(t, e.inst1, map[string]any{"title": "Paper"})
	first := e.mountItem(t, e.inst1, paper, problem, 10, nil)
	second := e.mountItem(t, e.inst1, paper, problem, 20, nil)
	startAssessment(t, e.stuA, base+paper)
	submitAssessment(t, e.stuA, base+paper+"/items/"+first, "4")
	check(e.stuA, "Paper")
	last := submitAssessment(t, e.stuA, base+paper+"/items/"+second, "4")
	check(e.stuA)
	awaitAssessmentEvaluation(t, e.stuA, last.Evaluation.ID.String())
}

func TestHome_RecentPractice(t *testing.T) {
	e := newAssessEnv(t, true)
	problem, revision := e.publishObjective(t, e.inst1, "public", validObjectiveDraftConfig("4"))
	path := "/api/v1/problems/" + problem
	for range 2 {
		result := createFreePracticeObjectiveSubmission(t, e.stuA, problem, "4")
		awaitAssessmentEvaluation(t, e.stuA, result.Evaluation.ID.String())
	}
	check := func(c *testkit.CookieClient, want ...string) {
		t.Helper()
		var data struct {
			Problems []struct{ ID string } `json:"problems"`
		}
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/home/practice", nil), http.StatusOK, &data)
		var ids []string
		for _, p := range data.Problems {
			ids = append(ids, p.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("practice = %v, want %v", ids, want)
		}
	}
	check(e.stuA, problem)
	check(e.stuB)
	check(e.admin)
	if assessmentStatus(t, e.inst1, http.MethodPost, path+"/revisions/"+revision+"/archive", nil) != http.StatusOK {
		t.Fatal("archive practice problem")
	}
	check(e.stuA)
}

func TestHome_RecentVisibleFeedback(t *testing.T) {
	e := newAssessEnv(t, false)
	f := scheduleFixtureFor(e.h, e.admin)
	node := f.node(t, "feedback")
	problem := f.publish(t, e.inst1)
	practice := createFreePracticeObjectiveSubmission(t, e.stuA, problem, "4")
	f.finishRejudge(t, node, practice.Evaluation.ID, "")
	id := e.createAssessment(t, e.inst1, map[string]any{"title": "Final", "during_assessment": "full_feedback"})
	path := "/api/v1/assessments/" + id
	item := e.mountItem(t, e.inst1, id, problem, 37, map[string]any{
		"policy_overrides": map[string]any{"during_assessment": "none"},
	})
	startAssessment(t, e.stuA, path)
	paper := submitAssessment(t, e.stuA, path+"/items/"+item, "4")
	f.finishRejudge(t, node, paper.Evaluation.ID, "")
	check := func(c *testkit.CookieClient, want ...string) {
		t.Helper()
		var data struct {
			Feedback []struct {
				ID      string   `json:"id"`
				Verdict string   `json:"effective_verdict"`
				Points  *float64 `json:"effective_points"`
			} `json:"feedback"`
		}
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/home/feedback", nil), http.StatusOK, &data)
		var ids []string
		for _, result := range data.Feedback {
			ids = append(ids, result.ID)
			if result.Verdict != "Accepted" || (result.ID == paper.Submission.ID.String() && (result.Points == nil || *result.Points != 37)) {
				t.Fatalf("unexpected effective result: %+v", result)
			}
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("feedback = %v, want %v", ids, want)
		}
	}
	check(e.stuA, practice.Submission.ID.String())
	check(e.admin)
	check(e.stuB)
	if assessmentStatus(t, e.inst1, http.MethodPost, path+"/close", nil) != http.StatusNoContent {
		t.Fatal("close assessment")
	}
	check(e.stuA, paper.Submission.ID.String(), practice.Submission.ID.String())
}
