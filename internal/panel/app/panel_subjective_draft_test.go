package app_test

import (
	"net/http"
	"reflect"
	"testing"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/testkit"
)

func TestPanel_SubjectiveDraft_OnlyFreezeReviewedVersion(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	author := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerBuiltinGroupPlugins(t, author)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.EnabledPlugins = []string{"builtin.subjective"}
	})
	created := scheduleJSON(t, author.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"plugin_id": "builtin.subjective", "plugin_version": "1.0.0", "statement_md": "$$x$$",
	}), http.StatusCreated)["problem"].(map[string]any)
	if created["title"] != "" {
		t.Fatalf("unexpected title for untitled draft: %v", created["title"])
	}
	path := "/api/v1/problems/" + created["id"].(string)
	publish := func(version int, status int) {
		t.Helper()
		responseJSON(t, author.DoJSON(t, http.MethodPost, path+"/publish", map[string]any{"expected_draft_version": version}), status, nil)
	}
	patch := func(version int, title, stem string, config any, status int) {
		t.Helper()
		responseJSON(t, author.DoJSON(t, http.MethodPatch, path, map[string]any{
			"expected_draft_version": version, "title": title, "statement_md": stem, "draft_config": config,
		}), status, nil)
	}
	publish(1, http.StatusBadRequest)
	patch(1, "Question", "$$x$$", []any{}, http.StatusBadRequest)
	patch(1, "Question", "$$x$$", nil, http.StatusBadRequest)
	patch(1, "Question", "$$x$$", created["draft_config"], http.StatusOK)
	incomplete := map[string]any{"answer_mode": "online", "manual_grading": map[string]any{"mode": "holistic", "max_points": nil}}
	patch(2, "", "", incomplete, http.StatusOK)
	patch(2, "Stale", "Stale", created["draft_config"], http.StatusConflict)
	reopened := scheduleJSON(t, author.DoJSON(t, http.MethodGet, path, nil), http.StatusOK)["problem"].(map[string]any)
	if reopened["title"] != "" || reopened["statement_md"] != "" || !reflect.DeepEqual(reopened["draft_config"], incomplete) {
		t.Fatalf("incomplete draft changed: %v", reopened)
	}
	patch(3, "Question", "$$x$$", incomplete, http.StatusOK)
	publish(4, http.StatusBadRequest)
	patch(4, "Question", "$$x$$", created["draft_config"], http.StatusOK)
	publish(4, http.StatusConflict)
	published := scheduleJSON(t, author.DoJSON(t, http.MethodPost, path+"/publish", map[string]any{
		"expected_draft_version": 5,
	}), http.StatusCreated)
	// First publication assigns a code. The next edit must not require reloading the editor.
	current := scheduleJSON(t, author.DoJSON(t, http.MethodGet, path, nil), http.StatusOK)["problem"].(map[string]any)
	if published["draft_version"] != current["draft_version"] || published["slug"] != current["slug"] {
		t.Fatalf("publication returned stale draft identity: %v", published)
	}
	patch(int(published["draft_version"].(float64)), "Next draft", "Next question", incomplete, http.StatusOK)
	revisions := scheduleJSON(t, author.DoJSON(t, http.MethodGet, path+"/revisions", nil), http.StatusOK)["revisions"].([]any)
	if len(revisions) != 1 || revisions[0].(map[string]any)["title"] != "Question" {
		t.Fatalf("expected only the reviewed version, got %v", revisions)
	}
}
