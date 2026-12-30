package app_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/testkit"
)

func TestHome_RecentMaintenance(t *testing.T) {
	e := newAssessEnv(t, true)
	older, _ := e.publishObjective(t, e.inst1, "private", validObjectiveDraftConfig("4"))
	e.h.Clock.Advance(time.Second)
	shared, _ := e.publishObjective(t, e.inst2, "private", validObjectiveDraftConfig("3"))
	path := "/api/v1/problems/" + shared + "/maintainers"
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, path, map[string]any{"user_id": e.ids["inst1"]}), http.StatusCreated, nil)
	e.h.Clock.Advance(time.Second)
	e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	check := func(c *testkit.CookieClient, want ...string) {
		t.Helper()
		var data struct{ Problems []struct{ ID string } }
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/home/maintenance", nil), http.StatusOK, &data)
		var got []string
		for _, problem := range data.Problems {
			got = append(got, problem.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("recent maintenance = %v, want %v", got, want)
		}
	}
	check(e.inst1, shared, older)
	check(e.admin)
	check(e.stuA)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, path, map[string]any{"user_id": e.ids["stua"]}), http.StatusCreated, nil)
	check(e.stuA, shared)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodDelete, path+"/"+e.ids["stua"], nil), http.StatusOK, nil)
	check(e.stuA)
}

func TestHome_RecentManagement(t *testing.T) {
	e := newAssessEnv(t, false)
	first := e.createAssessment(t, e.inst1, nil)
	e.h.Clock.Advance(time.Second)
	second := e.createAssessment(t, e.inst1, nil)
	grant := func(id, role string) {
		t.Helper()
		e.h.Clock.Advance(time.Second)
		responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+id+"/members", map[string]any{
			"user_id": e.ids["stua"], "role": role,
		}), http.StatusCreated, nil)
	}
	check := func(c *testkit.CookieClient, want ...string) {
		t.Helper()
		var data struct{ Assessments []struct{ ID string } }
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/home/management", nil), http.StatusOK, &data)
		var got []string
		for _, assessment := range data.Assessments {
			got = append(got, assessment.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("recent management = %v, want %v", got, want)
		}
	}
	grant(first, "grader")
	check(e.stuA)
	check(e.admin)
	grant(second, "manager")
	grant(first, "manager")
	check(e.stuA, first, second)
	check(e.inst1, second, first)
	e.h.Clock.Advance(time.Second)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+second+"/close", nil), http.StatusNoContent, nil)
	check(e.stuA, second, first)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodDelete, "/api/v1/assessments/"+first+"/members/"+e.ids["stua"]+"?role=manager", nil), http.StatusNoContent, nil)
	check(e.stuA, second)
}

func TestHome_Teaching(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	var members []map[string]any
	for _, id := range []string{"first", "second"} {
		problem, revision, _ := createAndPublishAtomicProblem(t, e.inst1, id, "private", "builtin.subjective", map[string]any{
			"answer_mode": "online", "manual_grading": map[string]any{"mode": "holistic", "max_points": 10},
		})
		members = append(members, map[string]any{"member_id": id, "source_problem_id": problem, "pinned_source_revision_id": revision, "points": 10})
	}
	group, _ := createAndPublishProblemGroup(t, e.inst1, "Proofs", "", "private", members)
	id := e.createAssessment(t, e.inst1, nil)
	path := "/api/v1/assessments/" + id
	item := e.mountItem(t, e.inst1, id, group, 20, nil)
	submit := func(c *testkit.CookieClient) string {
		t.Helper()
		startAssessment(t, c, path)
		var sub service.CreateSubmissionResult
		responseJSON(t, c.DoJSON(t, http.MethodPost, path+"/items/"+item+"/submissions", map[string]any{
			"answer_payload": map[string]any{"schema_version": "1", "content": map[string]any{
				"first": map[string]any{"text": "First answer"}, "second": map[string]any{"text": "Second answer"},
			}},
		}), http.StatusCreated, &sub)
		parent := sub.Evaluation.ID.String()
		waitForGroupEvalStatus(t, e.inst1, parent, 10*time.Second, "AwaitingReview")
		return "/api/v1/evaluations/" + parent + "/reviews"
	}
	submit(e.stuA)
	reviews := submit(e.stuB)
	grant := func(user, role string) {
		t.Helper()
		responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/members", map[string]any{
			"user_id": user, "role": role,
		}), http.StatusCreated, nil)
	}
	grant(e.ids["stua"], "grader")
	grant(e.ids["inst1"], "grader") // Also a manager.
	check := func(c *testkit.CookieClient, pending int, manage bool) {
		t.Helper()
		var data struct {
			Assessments []struct {
				ID      string
				Manage  bool
				Pending int
			}
		}
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/home/teaching", nil), http.StatusOK, &data)
		rows := data.Assessments
		if pending < 0 && len(rows) == 0 {
			return
		}
		if len(rows) != 1 || rows[0].ID != id || rows[0].Pending != pending || rows[0].Manage != manage {
			t.Fatalf("teaching = %+v, want pending=%d manage=%v", rows, pending, manage)
		}
	}
	check(e.stuA, 1, false)
	check(e.inst1, 2, true)
	check(e.admin, -1, false)
	grant(e.userID(t, e.admin), "grader")
	check(e.admin, 2, false)
	postReview(t, e.inst1, reviews, map[string]any{"member_id": "first", "kind": "initial_review", "score": 5})
	check(e.stuA, 1, false)
	postReview(t, e.inst1, reviews, map[string]any{"member_id": "second", "kind": "initial_review", "score": 0})
	check(e.stuA, 0, false)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodDelete, path+"/members/"+e.ids["stua"]+"?role=grader", nil), http.StatusNoContent, nil)
	check(e.stuA, -1, false)
}
