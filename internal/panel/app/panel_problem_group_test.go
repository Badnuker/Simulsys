package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func sampleValidObjectiveSingleConfig() map[string]any {
	return map[string]any{
		"kind":   "single_choice",
		"points": 10,
		"options": []map[string]any{
			{"option_id": "opt_a", "content_md": "Alpha"},
			{"option_id": "opt_b", "content_md": "Beta"},
		},
		"answer_key":                   "opt_a",
		"explanation_md":               "Secret explanation that must never leak",
		"show_explanation_in_practice": false,
	}
}

func sampleValidSubjectiveConfig() map[string]any {
	return map[string]any{
		"min_words":      1,
		"max_words":      500,
		"answer_mode":    "online",
		"manual_grading": map[string]any{"mode": "holistic", "max_points": 10, "reference_answer_md": "Secret rubric answer"},
	}
}

func createAndPublishAtomicProblem(
	t *testing.T,
	client *testkit.CookieClient,
	title, visibility, pluginID string,
	cfg map[string]any,
) (problemID, revisionID, slug string) {
	t.Helper()
	resp := client.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          title,
		"statement_md":   "Stem for " + title,
		"visibility":     visibility,
		"plugin_id":      pluginID,
		"plugin_version": "1.0.0",
		"draft_config":   cfg,
	})
	var created struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create atomic problem %q failed: %d", title, resp.StatusCode)
	}

	pubResp := client.DoJSON(t, http.MethodPost, "/api/v1/problems/"+created.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": created.Problem.DraftVersion,
	})
	var pubBody struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(pubResp.Body).Decode(&pubBody)
	pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusCreated {
		t.Fatalf("publish atomic problem %q failed: %d", title, pubResp.StatusCode)
	}

	getResp := client.DoJSON(t, http.MethodGet, "/api/v1/problems/"+created.Problem.ID, nil)
	var detail struct {
		Problem struct {
			Slug string `json:"slug"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(getResp.Body).Decode(&detail)
	getResp.Body.Close()
	return created.Problem.ID, pubBody.Revision.ID, detail.Problem.Slug
}

func TestPanel_ProblemGroup_Lifecycle_Sequence_Immutability_AndDiscard(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-lifecycle-node"
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Register builtin.objective and builtin.subjective.
	for _, rawManifest := range [][]byte{builtinmanifests.ObjectiveJSON(), builtinmanifests.SubjectiveJSON()} {
		var m any
		_ = json.Unmarshal(rawManifest, &m)
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": m})
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("register plugin failed: %d", r.StatusCode)
		}
	}

	// Publish two atomic problems -> P1000 and P1001.
	objID, objRevID, objSlug := createAndPublishAtomicProblem(t, admin, "Obj Q1", "public", "builtin.objective", sampleValidObjectiveSingleConfig())
	saID, saRevID, saSlug := createAndPublishAtomicProblem(t, admin, "SA Q2", "public", "builtin.subjective", sampleValidSubjectiveConfig())
	if objSlug != "P1000" || saSlug != "P1001" {
		t.Fatalf("expected atomic codes P1000/P1001, got %q/%q", objSlug, saSlug)
	}

	// Create an unpublished Problem Group draft -> must NOT consume G1000.
	draftResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"problem_kind": "group",
		"title":        "Throwaway Group Draft",
		"visibility":   "private",
	})
	var draftBody struct {
		Problem struct {
			ID              string `json:"id"`
			Slug            string `json:"slug"`
			ProblemKind     string `json:"problem_kind"`
			VisibilityScope string `json:"visibility_scope"`
			DraftVersion    int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(draftResp.Body).Decode(&draftBody)
	draftResp.Body.Close()
	if draftResp.StatusCode != http.StatusCreated {
		t.Fatalf("create group draft failed: %d", draftResp.StatusCode)
	}
	if draftBody.Problem.ProblemKind != "group" || draftBody.Problem.VisibilityScope != "library" || draftBody.Problem.Slug != "" {
		t.Fatalf("unexpected group draft fields: %+v", draftBody.Problem)
	}

	// Immutability: cannot convert group -> atomic or atomic -> group.
	mutGroupResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+draftBody.Problem.ID, map[string]any{
		"problem_kind": "atomic",
	})
	mutGroupResp.Body.Close()
	if mutGroupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 PROBLEM_KIND_IMMUTABLE when changing group->atomic, got %d", mutGroupResp.StatusCode)
	}
	mutAtomicResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+objID, map[string]any{
		"problem_kind": "group",
	})
	mutAtomicResp.Body.Close()
	if mutAtomicResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 PROBLEM_KIND_IMMUTABLE when changing atomic->group, got %d", mutAtomicResp.StatusCode)
	}

	// Discard unpublished Problem Group draft -> physically deleted, consumes zero G1000+ sequence.
	discardResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+draftBody.Problem.ID+"/draft/discard", map[string]any{
		"latest_revision_id": nil,
	})
	var discardBody struct {
		Deleted bool `json:"deleted"`
	}
	_ = json.NewDecoder(discardResp.Body).Decode(&discardBody)
	discardResp.Body.Close()
	if discardResp.StatusCode != http.StatusOK || !discardBody.Deleted {
		t.Fatalf("expected unpublished group draft to be physically deleted, status=%d deleted=%v", discardResp.StatusCode, discardBody.Deleted)
	}

	// Create real Problem Group, add 2 members, publish -> must get G1000!
	gResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"problem_kind": "group",
		"title":        "Quiz Set 1",
		"statement_md": "Shared reading material.",
		"visibility":   "public",
	})
	var gBody struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(gResp.Body).Decode(&gBody)
	gResp.Body.Close()
	if gResp.StatusCode != http.StatusCreated {
		t.Fatalf("create group failed: %d", gResp.StatusCode)
	}

	// Publishing an empty group must fail with 400.
	emptyPub := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+gBody.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": gBody.Problem.DraftVersion,
	})
	emptyPub.Body.Close()
	if emptyPub.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when publishing empty problem group, got %d", emptyPub.StatusCode)
	}

	// Add members via PUT.
	putResp := admin.DoJSON(t, http.MethodPut, "/api/v1/problems/"+gBody.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": gBody.Problem.DraftVersion,
		"members": []map[string]any{
			{"member_id": "m1", "source_problem_id": objID, "pinned_source_revision_id": objRevID, "points": 20},
			{"member_id": "m2", "source_problem_id": saID, "pinned_source_revision_id": saRevID, "points": 30},
		},
	})
	var putBody struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
			GroupSummary struct {
				MemberCount int     `json:"member_count"`
				TotalPoints float64 `json:"total_points"`
			} `json:"group_summary"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(putResp.Body).Decode(&putBody)
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK || putBody.Problem.GroupSummary.MemberCount != 2 || putBody.Problem.GroupSummary.TotalPoints != 50 {
		t.Fatalf("replace group members failed: status=%d body=%+v", putResp.StatusCode, putBody)
	}

	// Publish -> allocates G1000!
	pubResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+gBody.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": putBody.Problem.DraftVersion,
	})
	var pubBody struct {
		Revision struct {
			ID           string `json:"id"`
			RevisionNo   int    `json:"revision_no"`
			ProblemKind  string `json:"problem_kind"`
			GroupMembers []struct {
				MemberID               string  `json:"member_id"`
				ChildProblemRevisionID string  `json:"child_problem_revision_id"`
				Points                 float64 `json:"points"`
			} `json:"group_members"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(pubResp.Body).Decode(&pubBody)
	pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusCreated || len(pubBody.Revision.GroupMembers) != 2 {
		t.Fatalf("publish group failed: status=%d body=%+v", pubResp.StatusCode, pubBody)
	}

	// Verify slug == G1000.
	getG := admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+gBody.Problem.ID, nil)
	var gDetail struct {
		Problem struct {
			Slug         string `json:"slug"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(getG.Body).Decode(&gDetail)
	getG.Body.Close()
	if gDetail.Problem.Slug != "G1000" {
		t.Fatalf("expected first published Problem Group slug G1000, got %q", gDetail.Problem.Slug)
	}

	// Mutate published group draft (title + remove m2), then discard draft -> must revert both title and members!
	patchG := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+gBody.Problem.ID, map[string]any{
		"title":                  "Modified Title",
		"expected_draft_version": gDetail.Problem.DraftVersion,
	})
	var patchGBody struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(patchG.Body).Decode(&patchGBody)
	patchG.Body.Close()

	shrinkResp := admin.DoJSON(t, http.MethodPut, "/api/v1/problems/"+gBody.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": patchGBody.Problem.DraftVersion,
		"members": []map[string]any{
			{"member_id": "m1", "source_problem_id": objID, "pinned_source_revision_id": objRevID, "points": 99},
		},
	})
	shrinkResp.Body.Close()
	if shrinkResp.StatusCode != http.StatusOK {
		t.Fatalf("shrink members failed: %d", shrinkResp.StatusCode)
	}

	revertResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+gBody.Problem.ID+"/draft/discard", map[string]any{
		"latest_revision_id": pubBody.Revision.ID,
	})
	var revertBody struct {
		Deleted bool `json:"deleted"`
	}
	_ = json.NewDecoder(revertResp.Body).Decode(&revertBody)
	revertResp.Body.Close()
	if revertResp.StatusCode != http.StatusOK || revertBody.Deleted {
		t.Fatalf("expected revert (deleted=false), status=%d deleted=%v", revertResp.StatusCode, revertBody.Deleted)
	}

	afterRevert := admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+gBody.Problem.ID, nil)
	var afterBody struct {
		Problem struct {
			Title        string `json:"title"`
			GroupMembers []struct {
				MemberID string  `json:"member_id"`
				Points   float64 `json:"points"`
			} `json:"group_members"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(afterRevert.Body).Decode(&afterBody)
	afterRevert.Body.Close()
	if afterBody.Problem.Title != "Quiz Set 1" || len(afterBody.Problem.GroupMembers) != 2 || afterBody.Problem.GroupMembers[0].Points != 20 {
		t.Fatalf("expected reverted title & 2 members, got %+v", afterBody.Problem)
	}
}

func TestPanel_ProblemGroup_Members_NoNesting_Permissions_AndOptimisticLock(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-members-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	var objManifest any
	_ = json.Unmarshal(builtinmanifests.ObjectiveJSON(), &objManifest)
	r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": objManifest})
	r.Body.Close()

	// Seed two instructors.
	seedResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{"username": "inst_a", "email": "inst_a@simulsys.local", "display_name": "Inst A", "password": "Password123!", "global_role": "instructor"},
			{"username": "inst_b", "email": "inst_b@simulsys.local", "display_name": "Inst B", "password": "Password123!", "global_role": "instructor"},
		},
	})
	seedResp.Body.Close()
	if seedResp.StatusCode != http.StatusCreated {
		t.Fatalf("seed instructors failed: %d", seedResp.StatusCode)
	}
	instA := h.Login(t, "inst_a", "Password123!")
	instB := h.Login(t, "inst_b", "Password123!")

	// Inst A creates a private published atomic problem + an unpublished atomic draft + two groups.
	privObjID, _, _ := createAndPublishAtomicProblem(t, instA, "InstA Private", "private", "builtin.objective", sampleValidObjectiveSingleConfig())
	pubObjID, _, _ := createAndPublishAtomicProblem(t, instA, "InstA Public", "public", "builtin.objective", sampleValidObjectiveSingleConfig())

	unpubResp := instA.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Unpublished Atomic",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"visibility":     "public",
	})
	var unpubBody struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(unpubResp.Body).Decode(&unpubBody)
	unpubResp.Body.Close()

	g1Resp := instA.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{"problem_kind": "group", "title": "Group 1", "visibility": "public"})
	var g1 struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(g1Resp.Body).Decode(&g1)
	g1Resp.Body.Close()

	g2Resp := instB.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{"problem_kind": "group", "title": "Group 2", "visibility": "private"})
	var g2 struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(g2Resp.Body).Decode(&g2)
	g2Resp.Body.Close()

	// 1. Forbid self-nesting & cross-group nesting.
	selfNest := instA.DoJSON(t, http.MethodPut, "/api/v1/problems/"+g1.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": g1.Problem.DraftVersion,
		"members":                []map[string]any{{"source_problem_id": g1.Problem.ID, "points": 10}},
	})
	selfNest.Body.Close()
	if selfNest.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for self-nesting, got %d", selfNest.StatusCode)
	}

	crossNest := instB.DoJSON(t, http.MethodPut, "/api/v1/problems/"+g2.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": g2.Problem.DraftVersion,
		"members":                []map[string]any{{"source_problem_id": g1.Problem.ID, "points": 10}},
	})
	crossNest.Body.Close()
	if crossNest.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for nesting another problem group, got %d", crossNest.StatusCode)
	}

	// 2. Forbid unpublished atomic problem.
	unpubAdd := instA.DoJSON(t, http.MethodPut, "/api/v1/problems/"+g1.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": g1.Problem.DraftVersion,
		"members":                []map[string]any{{"source_problem_id": unpubBody.Problem.ID, "points": 10}},
	})
	unpubAdd.Body.Close()
	if unpubAdd.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unpublished source problem, got %d", unpubAdd.StatusCode)
	}

	// 3. Forbid non-positive points.
	zeroPts := instA.DoJSON(t, http.MethodPut, "/api/v1/problems/"+g1.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": g1.Problem.DraftVersion,
		"members":                []map[string]any{{"source_problem_id": pubObjID, "points": 0}},
	})
	zeroPts.Body.Close()
	if zeroPts.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-positive points, got %d", zeroPts.StatusCode)
	}

	// 4. Inst B cannot add Inst A's private atomic problem -> 403 Forbidden.
	forbidPriv := instB.DoJSON(t, http.MethodPut, "/api/v1/problems/"+g2.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": g2.Problem.DraftVersion,
		"members":                []map[string]any{{"source_problem_id": privObjID, "points": 10}},
	})
	forbidPriv.Body.Close()
	if forbidPriv.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when non-maintainer adds private source problem, got %d", forbidPriv.StatusCode)
	}

	// 5. Optimistic lock conflict on stale draft_version.
	staleResp := instA.DoJSON(t, http.MethodPost, "/api/v1/problems/"+g1.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": g1.Problem.DraftVersion + 99,
		"members":                []map[string]any{{"source_problem_id": pubObjID, "points": 10}},
	})
	staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 DRAFT_VERSION_CONFLICT on stale draft_version, got %d", staleResp.StatusCode)
	}
}

func TestPanel_ProblemGroup_FreezeSnapshot_ReferenceProtection_AndPrivateContextAccess(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-freeze-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	var objManifest any
	_ = json.Unmarshal(builtinmanifests.ObjectiveJSON(), &objManifest)
	r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": objManifest})
	r.Body.Close()

	// Seed instructor and student.
	seedResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{"username": "pg_inst", "email": "pg_inst@simulsys.local", "display_name": "PG Inst", "password": "Password123!", "global_role": "instructor"},
			{"username": "pg_stu", "email": "pg_stu@simulsys.local", "display_name": "PG Stu", "password": "Password123!", "global_role": "student"},
		},
	})
	var seeded struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	_ = json.NewDecoder(seedResp.Body).Decode(&seeded)
	seedResp.Body.Close()
	inst := h.Login(t, "pg_inst", "Password123!")
	stu := h.Login(t, "pg_stu", "Password123!")

	// Instructor publishes a PRIVATE objective problem (v1), then updates & publishes v2.
	privChildID, childRev1ID, _ := createAndPublishAtomicProblem(t, inst, "Secret Exam Q1 v1", "private", "builtin.objective", sampleValidObjectiveSingleConfig())

	// Instructor creates a PUBLIC Problem Group pinning childRev1ID, then publishes group v1.
	pubGroupResp := inst.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"problem_kind": "group",
		"title":        "Public Practice Group",
		"visibility":   "public",
	})
	var pubGroup struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(pubGroupResp.Body).Decode(&pubGroup)
	pubGroupResp.Body.Close()

	appendResp := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+pubGroup.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": pubGroup.Problem.DraftVersion,
		"members":                []map[string]any{{"member_id": "q1", "source_problem_id": privChildID, "pinned_source_revision_id": childRev1ID, "points": 25}},
	})
	var afterAppend struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(appendResp.Body).Decode(&afterAppend)
	appendResp.Body.Close()

	pubGRevResp := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+pubGroup.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": afterAppend.Problem.DraftVersion,
	})
	pubGRevResp.Body.Close()
	if pubGRevResp.StatusCode != http.StatusCreated {
		t.Fatalf("publish public group failed: %d", pubGRevResp.StatusCode)
	}

	// Update private child to v2 -> group's published revision must remain frozen at v1!
	patchChild := inst.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+privChildID, map[string]any{
		"title": "Secret Exam Q1 v2",
	})
	var patchedChild struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(patchChild.Body).Decode(&patchedChild)
	patchChild.Body.Close()
	pubChildV2 := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+privChildID+"/publish", map[string]any{
		"expected_draft_version": patchedChild.Problem.DraftVersion,
	})
	pubChildV2.Body.Close()
	if pubChildV2.StatusCode != http.StatusCreated {
		t.Fatalf("publish child v2 failed: %d", pubChildV2.StatusCode)
	}

	// Reference protection: hard-deleting childRev1ID must be blocked with 409 REVISION_IN_USE.
	delRevResp := inst.DoJSON(t, http.MethodDelete, "/api/v1/problems/"+privChildID+"/revisions/"+childRev1ID, nil)
	delRevResp.Body.Close()
	if delRevResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 REVISION_IN_USE when deleting frozen child revision, got %d", delRevResp.StatusCode)
	}

	// Student accesses public Problem Group -> succeeds, sees frozen v1 title & student-visible config, NO answer_key/explanation_md!
	stuGroupResp := stu.DoJSON(t, http.MethodGet, "/api/v1/problems/"+pubGroup.Problem.ID, nil)
	var stuGroupBody map[string]any
	_ = json.NewDecoder(stuGroupResp.Body).Decode(&stuGroupBody)
	stuGroupResp.Body.Close()
	if stuGroupResp.StatusCode != http.StatusOK {
		t.Fatalf("student GET public group failed: %d", stuGroupResp.StatusCode)
	}
	rawJSON, _ := json.Marshal(stuGroupBody)
	rawStr := string(rawJSON)
	if !strings.Contains(rawStr, "Secret Exam Q1 v1") || strings.Contains(rawStr, "Secret Exam Q1 v2") {
		t.Fatalf("expected frozen v1 snapshot in student group view, got %s", rawStr)
	}
	if strings.Contains(rawStr, "answer_key") || strings.Contains(rawStr, "Secret explanation") {
		t.Fatalf("student group view leaked secret answer_key or explanation_md: %s", rawStr)
	}

	// Student tries direct out-of-context URL access to private source problem -> MUST be 403 Forbidden!
	directProb := stu.DoJSON(t, http.MethodGet, "/api/v1/problems/"+privChildID, nil)
	directProb.Body.Close()
	if directProb.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on direct student access to private source problem, got %d", directProb.StatusCode)
	}
	directRev := stu.DoJSON(t, http.MethodGet, "/api/v1/problems/"+privChildID+"/revisions/"+childRev1ID, nil)
	directRev.Body.Close()
	if directRev.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on direct student access to private source revision, got %d", directRev.StatusCode)
	}

	// Now create a PRIVATE Problem Group containing the PRIVATE source problem, and attach it to an Assessment.
	privGroupResp := inst.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"problem_kind": "group",
		"title":        "Private Exam Group",
		"visibility":   "private",
	})
	var privGroup struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(privGroupResp.Body).Decode(&privGroup)
	privGroupResp.Body.Close()

	addPriv := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+privGroup.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": privGroup.Problem.DraftVersion,
		"members":                []map[string]any{{"member_id": "exam_q1", "source_problem_id": privChildID, "pinned_source_revision_id": childRev1ID, "points": 50}},
	})
	var addPrivBody struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(addPriv.Body).Decode(&addPrivBody)
	addPriv.Body.Close()

	pubPrivG := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+privGroup.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": addPrivBody.Problem.DraftVersion,
	})
	var pubPrivGBody struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(pubPrivG.Body).Decode(&pubPrivGBody)
	pubPrivG.Body.Close()

	// Create Assessment, add the private group as an item, and let student join.
	now := h.Clock.Now().UTC()
	aResp := inst.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{
		"title":               "Midterm Exam",
		"access_mode":         "public",
		"starts_at":           now.Add(-time.Minute).Format(time.RFC3339),
		"ends_at":             now.Add(time.Hour).Format(time.RFC3339),
		"late_policy":         "reject",
		"scoring_aggregation": "best_score",
		"during_assessment":   "score_and_verdict_only",
		"after_assessment":    "full_feedback",
	})
	var aBody struct {
		Assessment struct {
			ID string `json:"id"`
		} `json:"assessment"`
	}
	_ = json.NewDecoder(aResp.Body).Decode(&aBody)
	aResp.Body.Close()
	if aResp.StatusCode != http.StatusCreated {
		t.Fatalf("create assessment failed: %d", aResp.StatusCode)
	}

	itemResp := inst.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aBody.Assessment.ID+"/items", map[string]any{
		"problem_id":          privGroup.Problem.ID,
		"problem_revision_id": pubPrivGBody.Revision.ID,
		"ordinal":             1,
		"max_points":          50,
	})
	var itemBody struct {
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	_ = json.NewDecoder(itemResp.Body).Decode(&itemBody)
	itemResp.Body.Close()
	if itemResp.StatusCode != http.StatusCreated {
		t.Fatalf("add private group to assessment failed: %d", itemResp.StatusCode)
	}

	joinResp := stu.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aBody.Assessment.ID+"/join", map[string]any{})
	joinResp.Body.Close()
	if joinResp.StatusCode != http.StatusOK {
		t.Fatalf("student join assessment failed: %d", joinResp.StatusCode)
	}

	// Student reads Assessment item revision -> succeeds with context-inherited member public view (no secrets)!
	stuItemRev := stu.DoJSON(t, http.MethodGet, "/api/v1/assessments/"+aBody.Assessment.ID+"/items/"+itemBody.Item.ID+"/revision", nil)
	var stuItemBody map[string]any
	_ = json.NewDecoder(stuItemRev.Body).Decode(&stuItemBody)
	stuItemRev.Body.Close()
	if stuItemRev.StatusCode != http.StatusOK {
		t.Fatalf("student GET assessment item revision failed: %d", stuItemRev.StatusCode)
	}
	itemRaw, _ := json.Marshal(stuItemBody)
	itemStr := string(itemRaw)
	if !strings.Contains(itemStr, "exam_q1") || !strings.Contains(itemStr, "Alpha") {
		t.Fatalf("expected inlined frozen member public view in assessment item revision, got %s", itemStr)
	}
	if strings.Contains(itemStr, "answer_key") || strings.Contains(itemStr, "Secret explanation") {
		t.Fatalf("assessment item revision leaked secret fields: %s", itemStr)
	}

	// Out-of-context direct access to the private group AND private child remain 403!
	directPrivG := stu.DoJSON(t, http.MethodGet, "/api/v1/problems/"+privGroup.Problem.ID, nil)
	directPrivG.Body.Close()
	if directPrivG.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on direct student access to private group, got %d", directPrivG.StatusCode)
	}
}

func TestPanel_ProblemGroup_AuditFailClosed(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()
	if _, err := migrations.Run(ctx, tdb.Pool, fc); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}

	liveAudit := auth.NewAuditService(tdb.Pool, fc)
	liveUsers := auth.NewUserAdminService(tdb.Pool, nil, liveAudit, nil, fc)
	createdUsers, err := liveUsers.BatchImport(ctx, nil, []auth.BatchUserInput{
		{Username: "pg_audit_admin", Email: "pg_audit_admin@simulsys.local", DisplayName: "Admin", Password: "AdminPassword123!", GlobalRole: rbac.RoleAdmin},
	}, "json", "127.0.0.1")
	if err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	adminPrincipal := &auth.Principal{Type: auth.PrincipalHumanSession, User: createdUsers[0]}

	livePluginSvc := service.NewPluginService(tdb.Pool, liveAudit, fc)
	nilProbSvc := service.NewProblemService(tdb.Pool, livePluginSvc, nil, nil, nil, fc)
	liveProbSvc := service.NewProblemService(tdb.Pool, livePluginSvc, nil, nil, liveAudit, fc)

	// 1. CreateProblem(group) with nil auditSvc must fail closed.
	if _, err := nilProbSvc.CreateProblem(ctx, adminPrincipal, service.CreateProblemInput{
		ProblemKind: store.ProblemKindGroup,
		Title:       "Should Fail Closed",
		Visibility:  store.ProblemVisibilityPrivate,
	}); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on CreateProblem(group), got %v", err)
	}

	// Create with live audit, then verify ReplaceGroupDraftMembers, AppendGroupDraftMembers, PublishRevision, DiscardDraft all fail closed when auditSvc is nil.
	group, err := liveProbSvc.CreateProblem(ctx, adminPrincipal, service.CreateProblemInput{
		ProblemKind: store.ProblemKindGroup,
		Title:       "Live Group",
		Visibility:  store.ProblemVisibilityPrivate,
		IPAddress:   "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("create live group: %v", err)
	}

	if _, err := nilProbSvc.ReplaceGroupDraftMembers(ctx, adminPrincipal, group.ID, service.ReplaceGroupMembersInput{
		Members: []service.GroupMemberInput{},
	}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on ReplaceGroupDraftMembers, got %v", err)
	}
	if _, err := nilProbSvc.AppendGroupDraftMembers(ctx, adminPrincipal, group.ID, service.ReplaceGroupMembersInput{
		Members: []service.GroupMemberInput{{SourceProblemID: uuid.New(), Points: 10}},
	}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on AppendGroupDraftMembers, got %v", err)
	}
	if _, err := nilProbSvc.PublishRevision(ctx, adminPrincipal, group.ID, service.PublishRevisionInput{}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on PublishRevision(group), got %v", err)
	}
	if _, err := nilProbSvc.DiscardDraft(ctx, adminPrincipal, group.ID, nil, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on DiscardDraft(group), got %v", err)
	}
	if _, err := nilProbSvc.CreateInlineGroupMembers(ctx, adminPrincipal, group.ID, service.CreateInlineGroupMembersInput{
		Items: []service.CreateInlineGroupMemberItem{{Title: "Inline", PluginID: "builtin.objective", PluginVersion: "1.0.0", Points: 5}},
	}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on CreateInlineGroupMembers, got %v", err)
	}
	if _, err := nilProbSvc.PromoteGroupMember(ctx, adminPrincipal, group.ID, "m1", service.PromoteGroupMemberInput{}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on PromoteGroupMember, got %v", err)
	}
	if _, err := nilProbSvc.SyncGroupMembers(ctx, adminPrincipal, group.ID, service.SyncGroupMembersInput{}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable on SyncGroupMembers, got %v", err)
	}
}
