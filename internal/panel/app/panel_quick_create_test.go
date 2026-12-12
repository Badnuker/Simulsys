package app_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"simulsys/internal/testkit"
)

func TestPanel_QuickCreate_OptionalCode_AndListRevisions(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Register builtin.objective manifest.
	regResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	regResp.Body.Close()
	if regResp.StatusCode != http.StatusCreated {
		t.Fatalf("register plugin failed: %d", regResp.StatusCode)
	}

	// Creating a draft fills the title without allocating a Problem Code.
	resp1 := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	var body1 struct {
		Problem struct {
			ID          string          `json:"id"`
			ProblemCode string          `json:"slug"`
			Title       string          `json:"title"`
			DraftConfig json.RawMessage `json:"draft_config"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(resp1.Body).Decode(&body1)
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for quick-create, got %d", resp1.StatusCode)
	}
	if body1.Problem.ProblemCode != "" {
		t.Fatalf("draft consumed an automatic Problem Code: %q", body1.Problem.ProblemCode)
	}
	if body1.Problem.Title != "Untitled Problem" {
		t.Fatalf("expected title 'Untitled Problem', got %q", body1.Problem.Title)
	}
	if len(body1.Problem.DraftConfig) == 0 {
		t.Fatalf("expected default draft_config populated from manifest template, got empty")
	}

	// Multiple unnumbered drafts can coexist.
	resp2 := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	var body2 struct {
		Problem struct {
			ID          string `json:"id"`
			ProblemCode string `json:"slug"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&body2)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for second quick-create, got %d", resp2.StatusCode)
	}
	if body2.Problem.ProblemCode != "" {
		t.Fatalf("second draft consumed an automatic Problem Code: %q", body2.Problem.ProblemCode)
	}

	// An explicit Problem Code still reserves that value.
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

	// A duplicate Problem Code on create returns 409 Conflict.
	dupResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Duplicate Problem Code",
		"slug":           "P1002",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
	})
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 CONFLICT for duplicate Problem Code on create, got %d", dupResp.StatusCode)
	}

	// A duplicate Problem Code on update returns 409 Conflict.
	patchDup := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+body2.Problem.ID, map[string]any{
		"slug": "P1002",
	})
	patchDup.Body.Close()
	if patchDup.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 CONFLICT for duplicate Problem Code on update, got %d", patchDup.StatusCode)
	}

	// ListProblems returns latest_revision metadata.
	listResp := admin.DoJSON(t, http.MethodGet, "/api/v1/problems", nil)
	var listBody struct {
		Problems []struct {
			ID             string `json:"id"`
			ProblemCode    string `json:"slug"`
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
	foundManual := false
	for _, p := range listBody.Problems {
		if p.ProblemCode == "P1002" {
			foundManual = true
			if p.LatestRevision != nil {
				t.Fatalf("expected unpublished problem P1002 to have nil latest_revision, got %+v", p.LatestRevision)
			}
		}
	}
	if !foundManual {
		t.Fatalf("P1002 not found in ListProblems output")
	}
}
