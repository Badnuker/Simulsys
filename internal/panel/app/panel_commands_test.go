package app_test

import (
	"net/http"
	"testing"

	"simulsys/internal/panel/rbac"
	"simulsys/internal/testkit"
)

type commandResult struct {
	Kind, ID, Title, Slug string
}

func commands(t *testing.T, c *testkit.CookieClient, query string) []commandResult {
	t.Helper()
	var out struct{ Results []commandResult }
	responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/commands?"+query, nil), http.StatusOK, &out)
	return out.Results
}

func TestCommandsSearchOnlyAuthorizedTitlesAndCodes(t *testing.T) {
	e := newAssessEnv(t, true)
	id, _ := e.publishObjective(t, e.inst1, "public", validObjectiveDraftConfig("4"))
	privateID, _ := e.publishObjective(t, e.inst2, "private", validObjectiveDraftConfig("4"))
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+id, map[string]any{
		"title": "Revised draft", "statement_md": "NeverIndexed",
	}), http.StatusOK, nil)
	got := commands(t, e.stuA, "q=problem")
	if len(got) != 1 || got[0].Kind != "problem" || got[0].Title != "Assess Problem" || got[0].ID != id || got[0].Slug == "" {
		t.Fatalf("published titles: %+v", got)
	}
	if byCode := commands(t, e.stuA, "q="+got[0].Slug); len(byCode) != 1 || byCode[0] != got[0] {
		t.Fatalf("by code: %+v", byCode)
	}
	for _, q := range []string{"q=revised", "q=%25", "recent=" + privateID} {
		if result := commands(t, e.stuA, q); len(result) != 0 {
			t.Fatalf("unexpected results for %s: %+v", q, result)
		}
	}
	if got := commands(t, e.inst1, "q=revised"); len(got) != 1 || got[0].Kind != "edit" || got[0].ID != id {
		t.Fatalf("author draft: %+v", got)
	}
	if got := commands(t, e.inst1, "q=NeverIndexed"); len(got) != 0 {
		t.Fatalf("matched statement: %+v", got)
	}
}
func TestCommandsReauthorizeAssessmentVisits(t *testing.T) {
	e := newAssessEnv(t, false)
	id := e.createAssessment(t, e.inst1, map[string]any{
		"title": "Seminar", "access_mode": "roster_only", "description_md": "Unsearchable",
	})
	members := "/api/v1/assessments/" + id + "/members"
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, members, map[string]any{
		"user_id": e.ids["stuta"], "role": "grader",
	}), http.StatusCreated, nil)
	for _, query := range []string{"q=miNar", "recent=" + id} {
		if got := commands(t, e.stuTA, query); len(got) != 1 || got[0] != (commandResult{Kind: "assessment", ID: id, Title: "Seminar"}) {
			t.Fatalf("grader %s: %+v", query, got)
		}
		if got := commands(t, e.stuA, query); len(got) != 0 {
			t.Fatalf("nonmember %s: %+v", query, got)
		}
	}
	var token struct{ Token string }
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name": "catalog", "scopes": []string{rbac.ScopeProblemsRead}, "expires_in_seconds": 3600,
	}), http.StatusCreated, &token)
	responseJSON(t, e.h.PATClient(token.Token).DoJSON(t, http.MethodGet, "/api/v1/commands?q=Seminar", nil), http.StatusForbidden, nil)
	if got := commands(t, e.stuTA, "q=Unsearchable"); len(got) != 0 {
		t.Fatalf("matched description: %+v", got)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodDelete, members+"/"+e.ids["stuta"]+"?role=grader", nil), http.StatusNoContent, nil)
	if got := commands(t, e.stuTA, "recent="+id); len(got) != 0 {
		t.Fatalf("revoked access: %+v", got)
	}
}
