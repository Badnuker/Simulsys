package app_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	"simulsys/internal/testkit"
)

func TestPanel_AssessmentShuffling_ConfigPersistenceAndOverrides(t *testing.T) {
	e := newAssessEnv(t, true)
	now := e.h.Clock.Now().UTC()

	singleCfg := map[string]any{
		"kind": "single_choice",
		"options": []map[string]any{
			{"option_id": "opt_a", "content_md": "Alpha"},
			{"option_id": "opt_b", "content_md": "Beta"},
		},
		"answer_key": "opt_a",
	}
	probID, _ := e.publishObjective(t, e.inst1, "public", singleCfg)

	var created struct {
		Assessment struct {
			ID             string `json:"id"`
			ShuffleItems   bool   `json:"shuffle_items"`
			ShuffleOptions bool   `json:"shuffle_options"`
		} `json:"assessment"`
	}
	resp := e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{
		"title":           "Shuffle Config Exam",
		"access_mode":     "public",
		"starts_at":       now.Add(-time.Minute),
		"ends_at":         now.Add(2 * time.Hour),
		"shuffle_items":   true,
		"shuffle_options": true,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create assessment failed: %d", resp.StatusCode)
	}
	decodeBody(t, resp, &created)
	if !created.Assessment.ShuffleItems || !created.Assessment.ShuffleOptions {
		t.Fatalf("expected shuffle_items=true and shuffle_options=true on create, got %+v", created.Assessment)
	}

	// Non-manager cannot PATCH assessment shuffle settings.
	forbidResp := e.stuA.DoJSON(t, http.MethodPatch, "/api/v1/assessments/"+created.Assessment.ID, map[string]any{
		"shuffle_items":   false,
		"shuffle_options": false,
	})
	forbidResp.Body.Close()
	if forbidResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for student PATCH assessment, got %d", forbidResp.StatusCode)
	}

	// Manager updates assessment shuffle settings.
	var patched struct {
		Assessment struct {
			ShuffleItems   bool `json:"shuffle_items"`
			ShuffleOptions bool `json:"shuffle_options"`
		} `json:"assessment"`
	}
	patchResp := e.inst1.DoJSON(t, http.MethodPatch, "/api/v1/assessments/"+created.Assessment.ID, map[string]any{
		"shuffle_items":   false,
		"shuffle_options": true,
	})
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH assessment failed: %d", patchResp.StatusCode)
	}
	decodeBody(t, patchResp, &patched)
	if patched.Assessment.ShuffleItems || !patched.Assessment.ShuffleOptions {
		t.Fatalf("expected shuffle_items=false, shuffle_options=true after PATCH, got %+v", patched.Assessment)
	}

	// Add item with per-item override and then update it via PATCH.
	var added struct {
		Item struct {
			ID              string         `json:"id"`
			PolicyOverrides map[string]any `json:"policy_overrides"`
		} `json:"item"`
	}
	addResp := e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+created.Assessment.ID+"/items", map[string]any{
		"problem_id":       probID,
		"ordinal":          1,
		"max_points":       10,
		"policy_overrides": map[string]any{"shuffle_items": true, "shuffle_options": false},
	})
	if addResp.StatusCode != http.StatusCreated {
		t.Fatalf("add item failed: %d", addResp.StatusCode)
	}
	decodeBody(t, addResp, &added)
	if added.Item.PolicyOverrides["shuffle_items"] != true || added.Item.PolicyOverrides["shuffle_options"] != false {
		t.Fatalf("unexpected item policy_overrides on create: %+v", added.Item.PolicyOverrides)
	}

	var patchedItem struct {
		Item struct {
			ID              string         `json:"id"`
			PolicyOverrides map[string]any `json:"policy_overrides"`
		} `json:"item"`
	}
	patchItemResp := e.inst1.DoJSON(t, http.MethodPatch, "/api/v1/assessments/"+created.Assessment.ID+"/items/"+added.Item.ID, map[string]any{
		"policy_overrides": map[string]any{"shuffle_items": false, "shuffle_options": true},
	})
	if patchItemResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH assessment item failed: %d", patchItemResp.StatusCode)
	}
	decodeBody(t, patchItemResp, &patchedItem)
	if patchedItem.Item.PolicyOverrides["shuffle_items"] != false || patchedItem.Item.PolicyOverrides["shuffle_options"] != true {
		t.Fatalf("unexpected item policy_overrides after PATCH: %+v", patchedItem.Item.PolicyOverrides)
	}
}

func TestPanel_AssessmentShuffling_DeterministicOrderAndGradingConsistency(t *testing.T) {
	e := newAssessEnv(t, true)
	now := e.h.Clock.Now().UTC()

	// Import 2 additional students so we have 4 distinct attempts for high-confidence permutation divergence.
	imp := e.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "stuc", "email": "stuc@simulsys.local", "display_name": "StuC", "password": "StuPass123!", "global_role": "student"},
			{"username": "stud", "email": "stud@simulsys.local", "display_name": "StuD", "password": "StuPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import extra students failed: %d", imp.StatusCode)
	}
	stuC := e.h.Login(t, "stuc", "StuPass123!")
	stuD := e.h.Login(t, "stud", "StuPass123!")
	students := []*testkit.CookieClient{e.stuA, e.stuB, stuC, stuD}

	// Create 5 atomic objective problems (single_choice x2, multi_choice, true_false, fill_blank).
	makeSingle := func(prefix string) map[string]any {
		return map[string]any{
			"kind": "single_choice",
			"options": []map[string]any{
				{"option_id": prefix + "_1", "content_md": "Option 1"},
				{"option_id": prefix + "_2", "content_md": "Option 2"},
				{"option_id": prefix + "_3", "content_md": "Option 3"},
				{"option_id": prefix + "_4", "content_md": "Option 4"},
				{"option_id": prefix + "_5", "content_md": "Option 5"},
			},
			"answer_key":     prefix + "_3",
			"explanation_md": "Option 3 is correct.",
		}
	}
	pSingle1, rSingle1 := e.publishObjective(t, e.inst1, "public", makeSingle("s1"))
	pSingle2, rSingle2 := e.publishObjective(t, e.inst1, "public", makeSingle("s2"))
	pMulti, rMulti := e.publishObjective(t, e.inst1, "public", map[string]any{
		"kind": "multi_choice",
		"options": []map[string]any{
			{"option_id": "m_1", "content_md": "M1"},
			{"option_id": "m_2", "content_md": "M2"},
			{"option_id": "m_3", "content_md": "M3"},
			{"option_id": "m_4", "content_md": "M4"},
			{"option_id": "m_5", "content_md": "M5"},
		},
		"partial_credit_mode": "half_credit",
		"answer_key":          []string{"m_2", "m_4"},
	})
	pTF, rTF := e.publishObjective(t, e.inst1, "public", map[string]any{
		"kind":       "true_false",
		"answer_key": true,
	})
	pFill, rFill := e.publishObjective(t, e.inst1, "public", map[string]any{
		"kind": "fill_blank",
		"blanks": []map[string]any{
			{"blank_id": "b1", "accepted_answers": []string{"Go"}},
		},
	})

	// Create and publish Problem Group with shared statement_md.
	const sharedMaterial = "## Shared Reading Material\nMust stay pinned at the top."
	var createdGroup struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	grpResp := e.inst1.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":        "Shuffled Objective Group",
		"statement_md": sharedMaterial,
		"visibility":   "public",
		"problem_kind": "group",
	})
	if grpResp.StatusCode != http.StatusCreated {
		t.Fatalf("create group failed: %d", grpResp.StatusCode)
	}
	decodeBody(t, grpResp, &createdGroup)
	groupID := createdGroup.Problem.ID

	putMemResp := e.inst1.DoJSON(t, http.MethodPut, "/api/v1/problems/"+groupID+"/group/members", map[string]any{
		"members": []map[string]any{
			{"member_id": "mem_s1", "source_problem_id": pSingle1, "pinned_source_revision_id": rSingle1, "points": 20},
			{"member_id": "mem_s2", "source_problem_id": pSingle2, "pinned_source_revision_id": rSingle2, "points": 20},
			{"member_id": "mem_m", "source_problem_id": pMulti, "pinned_source_revision_id": rMulti, "points": 20},
			{"member_id": "mem_tf", "source_problem_id": pTF, "pinned_source_revision_id": rTF, "points": 20},
			{"member_id": "mem_fb", "source_problem_id": pFill, "pinned_source_revision_id": rFill, "points": 20},
		},
	})
	putMemResp.Body.Close()
	if putMemResp.StatusCode != http.StatusOK {
		t.Fatalf("put group members failed: %d", putMemResp.StatusCode)
	}
	e.publish(t, e.inst1, groupID)

	// Verify free-practice library view is NEVER shuffled.
	canonicalMembers := []string{"mem_s1", "mem_s2", "mem_m", "mem_tf", "mem_fb"}
	canonicalS1Opts := []string{"s1_1", "s1_2", "s1_3", "s1_4", "s1_5"}
	var freeGroup struct {
		Problem struct {
			LatestRevision struct {
				StatementMD  string `json:"statement_md"`
				GroupMembers []struct {
					MemberID            string         `json:"member_id"`
					PublicProblemConfig map[string]any `json:"public_problem_config"`
				} `json:"group_members"`
			} `json:"latest_revision"`
		} `json:"problem"`
	}
	decodeBody(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/problems/"+groupID, nil), &freeGroup)
	var gotFreeMembers []string
	for _, m := range freeGroup.Problem.LatestRevision.GroupMembers {
		gotFreeMembers = append(gotFreeMembers, m.MemberID)
	}
	if !reflect.DeepEqual(gotFreeMembers, canonicalMembers) {
		t.Fatalf("free practice group members should not be shuffled: got %v, want %v", gotFreeMembers, canonicalMembers)
	}
	if gotOpts := extractOptionIDs(freeGroup.Problem.LatestRevision.GroupMembers[0].PublicProblemConfig); !reflect.DeepEqual(gotOpts, canonicalS1Opts) {
		t.Fatalf("free practice options should not be shuffled: got %v, want %v", gotOpts, canonicalS1Opts)
	}

	// Create Assessment with shuffle_items=true, shuffle_options=true.
	var createdAssess struct {
		Assessment struct {
			ID string `json:"id"`
		} `json:"assessment"`
	}
	aResp := e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{
		"title":             "Randomized Midterm",
		"access_mode":       "public",
		"starts_at":         now.Add(-time.Minute),
		"ends_at":           now.Add(2 * time.Hour),
		"during_assessment": "score_and_verdict_only",
		"after_assessment":  "full_feedback",
		"shuffle_items":     true,
		"shuffle_options":   true,
	})
	if aResp.StatusCode != http.StatusCreated {
		t.Fatalf("create assessment failed: %d", aResp.StatusCode)
	}
	decodeBody(t, aResp, &createdAssess)
	assessID := createdAssess.Assessment.ID

	addItem := func(problemID string, ordinal int, overrides map[string]any) string {
		var out struct {
			Item struct {
				ID string `json:"id"`
			} `json:"item"`
		}
		r := e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assessID+"/items", map[string]any{
			"problem_id":       problemID,
			"ordinal":          ordinal,
			"max_points":       100,
			"policy_overrides": overrides,
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("add item %d failed: %d", ordinal, r.StatusCode)
		}
		decodeBody(t, r, &out)
		return out.Item.ID
	}
	itemShuffledGroup := addItem(groupID, 1, map[string]any{})
	itemShuffledSingle := addItem(pSingle1, 2, map[string]any{})
	itemUnshuffledGroup := addItem(groupID, 3, map[string]any{"shuffle_items": false, "shuffle_options": false})

	type itemRevResp struct {
		Revision struct {
			StatementMD         string         `json:"statement_md"`
			PublicProblemConfig map[string]any `json:"public_problem_config"`
			GroupMembers        []struct {
				MemberID            string         `json:"member_id"`
				PublicProblemConfig map[string]any `json:"public_problem_config"`
			} `json:"group_members"`
		} `json:"revision"`
	}

	// Before starting an attempt, fetching a shuffled item MUST return 409 ATTEMPT_REQUIRED
	// instead of leaking the unshuffled canonical order, while an explicitly unshuffled item still succeeds.
	for _, shuffledItemID := range []string{itemShuffledGroup, itemShuffledSingle} {
		preResp := e.stuA.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/assessments/%s/items/%s/revision", assessID, shuffledItemID), nil)
		var preErr struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.NewDecoder(preResp.Body).Decode(&preErr)
		preResp.Body.Close()
		if preResp.StatusCode != http.StatusConflict || preErr.Error.Code != "ATTEMPT_REQUIRED" {
			t.Fatalf("expected 409 ATTEMPT_REQUIRED before attempt for shuffled item %s, got %d (%q)", shuffledItemID, preResp.StatusCode, preErr.Error.Code)
		}
	}
	preUnshufResp := e.stuA.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/assessments/%s/items/%s/revision", assessID, itemUnshuffledGroup), nil)
	preUnshufResp.Body.Close()
	if preUnshufResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 before attempt for explicitly unshuffled item, got %d", preUnshufResp.StatusCode)
	}

	attemptIDs := make([]string, len(students))
	studentGroupOrders := make([][]string, len(students))
	studentGroupS1OptOrders := make([][]string, len(students))
	studentSingleOptOrders := make([][]string, len(students))

	for i, stu := range students {
		var att struct {
			Attempt struct {
				ID string `json:"id"`
			} `json:"attempt"`
		}
		ar := stu.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assessID+"/attempts", nil)
		if ar.StatusCode != http.StatusCreated {
			t.Fatalf("student %d start attempt failed: %d", i, ar.StatusCode)
		}
		decodeBody(t, ar, &att)
		attemptIDs[i] = att.Attempt.ID

		// Fetch shuffled group item TWICE to verify reload determinism.
		var rev1, rev2 itemRevResp
		decodeBody(t, stu.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/assessments/%s/items/%s/revision", assessID, itemShuffledGroup), nil), &rev1)
		decodeBody(t, stu.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/assessments/%s/items/%s/revision", assessID, itemShuffledGroup), nil), &rev2)

		if rev1.Revision.StatementMD != sharedMaterial {
			t.Fatalf("shared statement_md altered: got %q", rev1.Revision.StatementMD)
		}
		order1 := make([]string, 0, len(rev1.Revision.GroupMembers))
		order2 := make([]string, 0, len(rev2.Revision.GroupMembers))
		var s1Opts1, s1Opts2 []string
		for _, m := range rev1.Revision.GroupMembers {
			order1 = append(order1, m.MemberID)
			if m.MemberID == "mem_s1" {
				s1Opts1 = extractOptionIDs(m.PublicProblemConfig)
			}
			if m.MemberID == "mem_tf" {
				if _, hasOpts := m.PublicProblemConfig["options"]; hasOpts {
					t.Fatalf("true_false must not have options array: %+v", m.PublicProblemConfig)
				}
			}
		}
		for _, m := range rev2.Revision.GroupMembers {
			order2 = append(order2, m.MemberID)
			if m.MemberID == "mem_s1" {
				s1Opts2 = extractOptionIDs(m.PublicProblemConfig)
			}
		}
		if !reflect.DeepEqual(order1, order2) {
			t.Fatalf("student %d reload changed member order: %v vs %v", i, order1, order2)
		}
		if !reflect.DeepEqual(s1Opts1, s1Opts2) {
			t.Fatalf("student %d reload changed option order: %v vs %v", i, s1Opts1, s1Opts2)
		}
		studentGroupOrders[i] = order1
		studentGroupS1OptOrders[i] = s1Opts1

		// Fetch shuffled standalone single_choice item.
		var singleRev itemRevResp
		decodeBody(t, stu.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/assessments/%s/items/%s/revision", assessID, itemShuffledSingle), nil), &singleRev)
		studentSingleOptOrders[i] = extractOptionIDs(singleRev.Revision.PublicProblemConfig)

		// Fetch item with per-item override disabling shuffle -> must stay canonical.
		var unshufRev itemRevResp
		decodeBody(t, stu.DoJSON(t, http.MethodGet, fmt.Sprintf("/api/v1/assessments/%s/items/%s/revision", assessID, itemUnshuffledGroup), nil), &unshufRev)
		var unshufOrder []string
		for _, m := range unshufRev.Revision.GroupMembers {
			unshufOrder = append(unshufOrder, m.MemberID)
		}
		if !reflect.DeepEqual(unshufOrder, canonicalMembers) {
			t.Fatalf("student %d item override shuffle_items=false was still shuffled: %v", i, unshufOrder)
		}
		if gotOpts := extractOptionIDs(unshufRev.Revision.GroupMembers[0].PublicProblemConfig); !reflect.DeepEqual(gotOpts, canonicalS1Opts) {
			t.Fatalf("student %d item override shuffle_options=false was still shuffled: %v", i, gotOpts)
		}
	}

	// Verify different students see different orders (at least 2 distinct permutations among 4 students).
	if countDistinctOrders(studentGroupOrders) < 2 {
		t.Fatalf("expected different students to see different member orders, got %v", studentGroupOrders)
	}
	if countDistinctOrders(studentGroupS1OptOrders) < 2 {
		t.Fatalf("expected different students to see different group option orders, got %v", studentGroupS1OptOrders)
	}
	if countDistinctOrders(studentSingleOptOrders) < 2 {
		t.Fatalf("expected different students to see different standalone option orders, got %v", studentSingleOptOrders)
	}

	// Student A submits shuffled Problem Group and shuffled standalone item using stable IDs.
	submitAndWait := func(itemID string, content map[string]any) string {
		var subOut struct {
			Evaluation struct {
				ID string `json:"id"`
			} `json:"evaluation"`
		}
		r := e.stuA.DoJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/assessments/%s/items/%s/submissions", assessID, itemID), map[string]any{
			"assessment_attempt_id": attemptIDs[0],
			"answer_payload": map[string]any{
				"schema_version": "1",
				"content":        content,
			},
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("submit item %s failed: %d", itemID, r.StatusCode)
		}
		decodeBody(t, r, &subOut)

		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var ev struct {
				Evaluation struct {
					Status                   string   `json:"status"`
					Verdict                  *string  `json:"verdict"`
					EffectiveNormalizedScore *float64 `json:"effective_normalized_score"`
				} `json:"evaluation"`
			}
			decodeBody(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+subOut.Evaluation.ID, nil), &ev)
			if ev.Evaluation.Status == "Completed" {
				if ev.Evaluation.Verdict == nil || *ev.Evaluation.Verdict != "Accepted" {
					t.Fatalf("expected Accepted verdict on shuffled submission, got %+v", ev.Evaluation)
				}
				if ev.Evaluation.EffectiveNormalizedScore == nil || *ev.Evaluation.EffectiveNormalizedScore != 1.0 {
					t.Fatalf("expected 1.0 score on shuffled submission, got %+v", ev.Evaluation)
				}
				return subOut.Evaluation.ID
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for evaluation %s", subOut.Evaluation.ID)
		return ""
	}

	groupEvalID := submitAndWait(itemShuffledGroup, map[string]any{
		"mem_s1": map[string]any{"selected_option_id": "s1_3"},
		"mem_s2": map[string]any{"selected_option_id": "s2_3"},
		"mem_m":  map[string]any{"selected_option_ids": []string{"m_2", "m_4"}},
		"mem_tf": map[string]any{"boolean_answer": true},
		"mem_fb": map[string]any{"blank_answers": map[string]any{"b1": "Go"}},
	})
	singleEvalID := submitAndWait(itemShuffledSingle, map[string]any{
		"selected_option_id": "s1_3",
	})

	// Close assessment so full_feedback report (including options) is visible to Student A.
	closeResp := e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assessID+"/close", nil)
	closeResp.Body.Close()
	if closeResp.StatusCode != http.StatusNoContent {
		t.Fatalf("close assessment failed: %d", closeResp.StatusCode)
	}

	// Verify Grade Report preserves Student A's exact shuffled member order and option order.
	var groupEval struct {
		Evaluation struct {
			MemberEvaluations []struct {
				EvaluationID string `json:"evaluation_id"`
				MemberID     string `json:"member_id"`
				Report       struct {
					Metrics map[string]any `json:"metrics"`
				} `json:"report"`
			} `json:"member_evaluations"`
		} `json:"evaluation"`
	}
	decodeBody(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+groupEvalID, nil), &groupEval)
	var reportMemberOrder []string
	var reportS1Opts []string
	var memS1ChildEvalID string
	for _, m := range groupEval.Evaluation.MemberEvaluations {
		reportMemberOrder = append(reportMemberOrder, m.MemberID)
		if m.MemberID == "mem_s1" {
			memS1ChildEvalID = m.EvaluationID
			obj, _ := m.Report.Metrics["objective"].(map[string]any)
			reportS1Opts = extractOptionIDs(obj)
		}
	}
	if !reflect.DeepEqual(reportMemberOrder, studentGroupOrders[0]) {
		t.Fatalf("grade report member order %v does not match attempt item revision order %v", reportMemberOrder, studentGroupOrders[0])
	}
	if !reflect.DeepEqual(reportS1Opts, studentGroupS1OptOrders[0]) {
		t.Fatalf("grade report group option order %v does not match attempt item revision order %v", reportS1Opts, studentGroupS1OptOrders[0])
	}

	// Verify direct child GetEvaluation also uses the exact (attempt_id, revision_id, member_id) seed.
	var directChildEval struct {
		Evaluation struct {
			Report struct {
				Metrics map[string]any `json:"metrics"`
			} `json:"report"`
		} `json:"evaluation"`
	}
	decodeBody(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+memS1ChildEvalID, nil), &directChildEval)
	directChildObj, _ := directChildEval.Evaluation.Report.Metrics["objective"].(map[string]any)
	directChildOpts := extractOptionIDs(directChildObj)
	if !reflect.DeepEqual(directChildOpts, studentGroupS1OptOrders[0]) {
		t.Fatalf("direct child GetEvaluation option order %v does not match attempt item revision order %v", directChildOpts, studentGroupS1OptOrders[0])
	}

	var singleEval struct {
		Evaluation struct {
			Report struct {
				Metrics map[string]any `json:"metrics"`
			} `json:"report"`
		} `json:"evaluation"`
	}
	decodeBody(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+singleEvalID, nil), &singleEval)
	obj, _ := singleEval.Evaluation.Report.Metrics["objective"].(map[string]any)
	reportSingleOpts := extractOptionIDs(obj)
	if !reflect.DeepEqual(reportSingleOpts, studentSingleOptOrders[0]) {
		t.Fatalf("grade report standalone option order %v does not match attempt item revision order %v", reportSingleOpts, studentSingleOptOrders[0])
	}
}

func extractOptionIDs(cfg map[string]any) []string {
	rawOpts, ok := cfg["options"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(rawOpts))
	for _, item := range rawOpts {
		if m, ok := item.(map[string]any); ok {
			if id, ok := m["option_id"].(string); ok {
				out = append(out, id)
			}
		}
	}
	return out
}

func countDistinctOrders(orders [][]string) int {
	seen := make(map[string]struct{}, len(orders))
	for _, o := range orders {
		seen[fmt.Sprintf("%v", o)] = struct{}{}
	}
	return len(seen)
}
