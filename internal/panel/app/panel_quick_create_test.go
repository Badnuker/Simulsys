package app_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"simulsys/internal/testkit"
)

func TestPanel_QuickCreate_SequentialCode_AndListRevisions(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Register builtin.objective manifest.
	regResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	regResp.Body.Close()
	if regResp.StatusCode != http.StatusCreated {
		t.Fatalf("register plugin failed: %d", regResp.StatusCode)
	}

	// 1. Quick-create problem without slug or title -> auto-assigns P1000 and "Untitled Problem"
	resp1 := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	var body1 struct {
		Problem struct {
			ID          string          `json:"id"`
			Slug        string          `json:"slug"`
			Title       string          `json:"title"`
			DraftConfig json.RawMessage `json:"draft_config"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(resp1.Body).Decode(&body1)
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for quick-create, got %d", resp1.StatusCode)
	}
	if body1.Problem.Slug != "P1000" {
		t.Fatalf("expected auto-slug P1000, got %q", body1.Problem.Slug)
	}
	if body1.Problem.Title != "Untitled Problem" {
		t.Fatalf("expected title 'Untitled Problem', got %q", body1.Problem.Title)
	}
	if len(body1.Problem.DraftConfig) == 0 {
		t.Fatalf("expected default draft_config populated from manifest template, got empty")
	}

	// 2. Next quick-create -> auto-assigns P1001
	resp2 := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	var body2 struct {
		Problem struct {
			ID   string `json:"id"`
			Slug string `json:"slug"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&body2)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for second quick-create, got %d", resp2.StatusCode)
	}
	if body2.Problem.Slug != "P1001" {
		t.Fatalf("expected auto-slug P1001, got %q", body2.Problem.Slug)
	}

	// 3. Collision handling: manual creation with P1002, then next auto-assign skips P1002 to P1003
	manualResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Manual P1002",
		"slug":           "P1002",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	manualResp.Body.Close()
	if manualResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for manual P1002, got %d", manualResp.StatusCode)
	}

	resp3 := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	var body3 struct {
		Problem struct {
			Slug string `json:"slug"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(resp3.Body).Decode(&body3)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for third quick-create, got %d", resp3.StatusCode)
	}
	if body3.Problem.Slug != "P1003" {
		t.Fatalf("expected auto-slug P1003 (skipping P1002 collision), got %q", body3.Problem.Slug)
	}

	// 4. Duplicate slug on create returns 409 Conflict
	dupResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Duplicate Slug",
		"slug":           "P1000",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 CONFLICT for duplicate slug on create, got %d", dupResp.StatusCode)
	}

	// 5. Duplicate slug on update returns 409 Conflict
	patchDup := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+body2.Problem.ID, map[string]any{
		"slug": "P1000",
	})
	patchDup.Body.Close()
	if patchDup.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 CONFLICT for duplicate slug on update, got %d", patchDup.StatusCode)
	}

	// 6. ListProblems returns latest_revision metadata
	listResp := admin.DoJSON(t, http.MethodGet, "/api/v1/problems", nil)
	var listBody struct {
		Problems []struct {
			ID             string `json:"id"`
			Slug           string `json:"slug"`
			LatestRevision *struct {
				RevisionNo int `json:"revision_no"`
			} `json:"latest_revision"`
		} `json:"problems"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listBody)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for ListProblems, got %d", listResp.StatusCode)
	}
	// For unpublished problems, LatestRevision should be nil
	foundP1000 := false
	for _, p := range listBody.Problems {
		if p.Slug == "P1000" {
			foundP1000 = true
			if p.LatestRevision != nil {
				t.Fatalf("expected unpublished problem P1000 to have nil latest_revision, got %+v", p.LatestRevision)
			}
		}
	}
	if !foundP1000 {
		t.Fatalf("P1000 not found in ListProblems output")
	}
}
