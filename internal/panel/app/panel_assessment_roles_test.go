package app_test

import (
	"net/http"
	"testing"

	"simulsys/internal/panel/httpapi"
)

func TestAssessment_Roles_AccessModes_ItemBoundary_AndRevisionLock(t *testing.T) {
	e := newAssessEnv(t, true)

	// Students cannot create Assessments.
	if got := assessmentStatus(t, e.stuA, http.MethodPost, "/api/v1/assessments", baseAssessment(nil)); got != http.StatusForbidden {
		t.Fatalf("student create assessment: want 403, got %d", got)
	}

	// Instructor creates a roster_only Assessment and is auto-granted Assessment Manager.
	aid := e.createAssessment(t, e.inst1, map[string]any{"access_mode": "roster_only"})
	var members struct {
		Members []struct {
			UserID string `json:"user_id"`
			Role   string `json:"role"`
		} `json:"members"`
	}
	resp := e.inst1.DoJSON(t, http.MethodGet, "/api/v1/assessments/"+aid+"/members", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list members: %d", resp.StatusCode)
	}
	decodeBody(t, resp, &members)
	if len(members.Members) != 1 || members.Members[0].UserID != e.ids["inst1"] || members.Members[0].Role != "manager" {
		t.Fatalf("creator must be auto-granted manager, got %+v", members.Members)
	}

	// Non-manager cannot grant roles; manager can grant a plain Student as cross-course Assessment Grader.
	if got := assessmentStatus(t, e.stuA, http.MethodPost, "/api/v1/assessments/"+aid+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}); got != http.StatusForbidden {
		t.Fatalf("non-manager grant: want 403, got %d", got)
	}
	if got := assessmentStatus(t, e.inst2, http.MethodPost, "/api/v1/assessments/"+aid+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}); got != http.StatusForbidden {
		t.Fatalf("unrelated instructor grant: want 403, got %d", got)
	}
	if got := assessmentStatus(t, e.inst1, http.MethodPost, "/api/v1/assessments/"+aid+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}); got != http.StatusCreated {
		t.Fatalf("manager grant grader to student: want 201, got %d", got)
	}
	if logs := e.auditActions(t, "assessment.member_role_granted"); len(logs) != 1 || logs[0].TargetID != aid {
		t.Fatalf("expected one assessment.member_role_granted audit log for %s, got %+v", aid, logs)
	}
	if got := assessmentStatus(t, e.inst1, http.MethodDelete, "/api/v1/assessments/"+aid+"/members/"+e.ids["stuta"]+"?role=grader", nil); got != http.StatusNoContent && got != http.StatusOK {
		t.Fatalf("revoke grader: got %d", got)
	}
	if logs := e.auditActions(t, "assessment.member_role_revoked"); len(logs) != 1 {
		t.Fatalf("expected one assessment.member_role_revoked audit log, got %+v", logs)
	}
	// Re-grant for later assertions.
	if got := assessmentStatus(t, e.inst1, http.MethodPost, "/api/v1/assessments/"+aid+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}); got != http.StatusCreated {
		t.Fatalf("re-grant grader: %d", got)
	}
	// Cannot revoke the last Assessment Manager.
	if got := assessmentStatus(t, e.inst1, http.MethodDelete, "/api/v1/assessments/"+aid+"/members/"+e.ids["inst1"]+"?role=manager", nil); got != http.StatusConflict {
		t.Fatalf("revoking last manager: want 409, got %d", got)
	}

	// --- Assessment Item cross-author reference boundary ---
	privOther, _ := e.publishObjective(t, e.inst2, "private", validObjectiveDraftConfig("4"))
	pubOther, pubRev1 := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	privOwn, _ := e.publishObjective(t, e.inst1, "private", validObjectiveDraftConfig("4"))

	if got := assessmentStatus(t, e.inst1, http.MethodPost, "/api/v1/assessments/"+aid+"/items", map[string]any{"problem_id": privOther, "max_points": 10}); got != http.StatusForbidden {
		t.Fatalf("mounting another author's private problem: want 403, got %d", got)
	}
	// A Grader (even though also a global Student) or non-manager cannot add items.
	if got := assessmentStatus(t, e.stuTA, http.MethodPost, "/api/v1/assessments/"+aid+"/items", map[string]any{"problem_id": pubOther, "max_points": 10}); got != http.StatusForbidden {
		t.Fatalf("grader mounting item: want 403, got %d", got)
	}
	pubItem := e.mountItem(t, e.inst1, aid, pubOther, 40, nil)
	ownItem := e.mountItem(t, e.inst1, aid, privOwn, 60, map[string]any{"policy_overrides": map[string]any{"max_submissions": 3}})
	if pubItem == "" || ownItem == "" {
		t.Fatal("expected item ids")
	}
	// max_points must be positive.
	if got := assessmentStatus(t, e.inst1, http.MethodPost, "/api/v1/assessments/"+aid+"/items", map[string]any{"problem_id": pubOther, "max_points": 0}); got != http.StatusBadRequest {
		t.Fatalf("max_points=0: want 400, got %d", got)
	}
	// Unknown override keys are rejected.
	if got := assessmentStatus(t, e.inst1, http.MethodPost, "/api/v1/assessments/"+aid+"/items", map[string]any{"problem_id": pubOther, "max_points": 5, "policy_overrides": map[string]any{"bogus": 1}}); got != http.StatusBadRequest {
		t.Fatalf("unknown policy override: want 400, got %d", got)
	}

	// Referencing someone else's public problem grants NO Problem Maintainer / raw dataset rights.
	if got := assessmentStatus(t, e.inst1, http.MethodPatch, "/api/v1/problems/"+pubOther, map[string]any{"title": "hijack"}); got != http.StatusForbidden {
		t.Fatalf("manager patching referenced public problem draft: want 403, got %d", got)
	}
	if got := assessmentStatus(t, e.inst1, http.MethodGet, "/api/v1/problems/"+pubOther+"/dataset", nil); got != http.StatusForbidden {
		t.Fatalf("manager downloading referenced problem dataset: want 403, got %d", got)
	}
	var prob map[string]any
	decodeBody(t, e.inst1.DoJSON(t, http.MethodGet, "/api/v1/problems/"+pubOther, nil), &prob)
	if _, authoring := prob["problem"].(map[string]any)["draft_config"]; authoring {
		t.Fatalf("referencing a public problem must not expose the authoring view")
	}

	// A Problem Revision locked by an Assessment Item cannot be hard-deleted.
	del := e.inst2.DoJSON(t, http.MethodDelete, "/api/v1/problems/"+pubOther+"/revisions/"+pubRev1, nil)
	if code := decodeErrCode(t, del); del.StatusCode != http.StatusConflict || code != httpapi.CodeRevisionInUse {
		t.Fatalf("deleting item-locked revision: want 409 REVISION_IN_USE, got %d %s", del.StatusCode, code)
	}
	del.Body.Close()

	// --- Access modes (enforced on entry via Assessment Attempt start) ---
	// roster_only: not on roster -> 403 ACCESS_DENIED; after roster add -> 201.
	if got := assessmentStatus(t, e.stuA, http.MethodPost, "/api/v1/assessments/"+aid+"/attempts", nil); got != http.StatusForbidden {
		t.Fatalf("roster_only attempt by non-roster student: want 403, got %d", got)
	}
	if got := assessmentStatus(t, e.stuA, http.MethodPost, "/api/v1/assessments/"+aid+"/join", map[string]any{}); got != http.StatusForbidden {
		t.Fatalf("roster_only self-join: want 403, got %d", got)
	}
	if got := assessmentStatus(t, e.inst1, http.MethodPost, "/api/v1/assessments/"+aid+"/members", map[string]any{"user_id": e.ids["stua"], "role": "participant"}); got != http.StatusCreated {
		t.Fatalf("add roster participant: %d", got)
	}
	if got := assessmentStatus(t, e.stuA, http.MethodPost, "/api/v1/assessments/"+aid+"/attempts", nil); got != http.StatusCreated {
		t.Fatalf("roster_only attempt by roster student: want 201, got %d", got)
	}

	// invite_code: wrong code denied, right code admitted.
	var inv struct {
		Assessment struct {
			ID         string `json:"id"`
			InviteCode string `json:"invite_code"`
		} `json:"assessment"`
	}
	decodeBody(t, e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments", baseAssessment(map[string]any{"access_mode": "invite_code", "invite_code": "SESAME"})), &inv)
	iid := inv.Assessment.ID
	if got := assessmentStatus(t, e.stuB, http.MethodPost, "/api/v1/assessments/"+iid+"/attempts", nil); got != http.StatusForbidden {
		t.Fatalf("invite_code attempt before join: want 403, got %d", got)
	}
	if got := assessmentStatus(t, e.stuB, http.MethodPost, "/api/v1/assessments/"+iid+"/join", map[string]any{"invite_code": "WRONG"}); got != http.StatusForbidden {
		t.Fatalf("wrong invite code: want 403, got %d", got)
	}
	if got := assessmentStatus(t, e.stuB, http.MethodPost, "/api/v1/assessments/"+iid+"/join", map[string]any{"invite_code": "SESAME"}); got != http.StatusOK && got != http.StatusCreated {
		t.Fatalf("correct invite code: got %d", got)
	}
	if got := assessmentStatus(t, e.stuB, http.MethodPost, "/api/v1/assessments/"+iid+"/attempts", nil); got != http.StatusCreated {
		t.Fatalf("invite_code attempt after join: want 201, got %d", got)
	}

	// public: any authenticated student may start an attempt without explicit join.
	pid := e.createAssessment(t, e.inst1, map[string]any{"access_mode": "public"})
	if got := assessmentStatus(t, e.stuTA, http.MethodPost, "/api/v1/assessments/"+pid+"/attempts", nil); got != http.StatusCreated {
		t.Fatalf("public attempt: want 201, got %d", got)
	}
}
