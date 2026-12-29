package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/testkit"
)

func registerBuiltinGroupPlugins(t *testing.T, admin *testkit.CookieClient) {
	t.Helper()
	for _, rawManifest := range [][]byte{builtinmanifests.ObjectiveJSON(), builtinmanifests.SubjectiveJSON()} {
		var m any
		_ = json.Unmarshal(rawManifest, &m)
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": m})
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("register plugin failed: %d", r.StatusCode)
		}
	}
}

func TestPanel_ProblemGroup_InlineAuthoring_AtomicPublish_Rollback_AndIsolation(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-inline-node"
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerBuiltinGroupPlugins(t, admin)

	// Register a synthetic third-party plugin to verify declarative inline eligibility.
	thirdPartyManifest := map[string]any{
		"plugin_id":          "plugin.verilog_sim",
		"version":            "1.0.0",
		"plugin_api_version": "v1",
		"execution_mode":     "single_shot",
		"display_name":       "Verilog Sim",
		"base_capabilities":  []string{"plugin:plugin.verilog_sim@^1.0"},
		"problem_config_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
		"answer_payload_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
		"ui_schema": map[string]any{
			"problem_editor": map[string]any{"widget": "form"},
		},
	}
	regTP := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": thirdPartyManifest})
	regTP.Body.Close()
	if regTP.StatusCode != http.StatusCreated {
		t.Fatalf("register third-party plugin failed: %d", regTP.StatusCode)
	}

	// Verify GET /api/v1/plugins declaratively reports supports_inline_group_authoring.
	listPluginsResp := admin.DoJSON(t, http.MethodGet, "/api/v1/plugins?enabled=true", nil)
	var pluginsBody struct {
		Plugins []struct {
			PluginID                     string `json:"plugin_id"`
			SupportsInlineGroupAuthoring bool   `json:"supports_inline_group_authoring"`
		} `json:"plugins"`
	}
	_ = json.NewDecoder(listPluginsResp.Body).Decode(&pluginsBody)
	listPluginsResp.Body.Close()
	if listPluginsResp.StatusCode != http.StatusOK {
		t.Fatalf("list plugins failed: %d", listPluginsResp.StatusCode)
	}
	inlineSupport := map[string]bool{}
	for _, pl := range pluginsBody.Plugins {
		inlineSupport[pl.PluginID] = pl.SupportsInlineGroupAuthoring
	}
	if !inlineSupport["builtin.objective"] || !inlineSupport["builtin.subjective"] || inlineSupport["plugin.verilog_sim"] {
		t.Fatalf("unexpected supports_inline_group_authoring map: %+v", inlineSupport)
	}

	// Create a public Problem Group draft.
	gResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"problem_kind": "group",
		"title":        "Inline Quiz Group",
		"statement_md": "Shared reading material.",
		"visibility":   "public",
	})
	var groupBody struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(gResp.Body).Decode(&groupBody)
	gResp.Body.Close()
	if gResp.StatusCode != http.StatusCreated {
		t.Fatalf("create group failed: %d", gResp.StatusCode)
	}

	// Non-eligible third-party plugin must be rejected for inline authoring.
	badInlineResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupBody.Problem.ID+"/group/inline-members", map[string]any{
		"expected_draft_version": groupBody.Problem.DraftVersion,
		"items": []map[string]any{
			{
				"title":          "Illegal Verilog Inline",
				"statement_md":   "Should fail",
				"plugin_id":      "plugin.verilog_sim",
				"plugin_version": "1.0.0",
				"draft_config":   map[string]any{},
				"points":         10,
			},
		},
	})
	badInlineResp.Body.Close()
	if badInlineResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-eligible third-party inline plugin, got %d", badInlineResp.StatusCode)
	}

	// Create 2 inline group_private objective members: Q1 valid, Q2 invalid answer_key.
	invalidObjCfg := map[string]any{
		"kind":   "single_choice",
		"points": 5,
		"options": []map[string]any{
			{"option_id": "opt_a", "content_md": "One"},
			{"option_id": "opt_b", "content_md": "Two"},
		},
		"answer_key": "opt_nonexistent",
	}
	createInlineResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupBody.Problem.ID+"/group/inline-members", map[string]any{
		"expected_draft_version": groupBody.Problem.DraftVersion,
		"items": []map[string]any{
			{
				"member_id":      "inline_q1",
				"title":          "Inline Q1",
				"statement_md":   "What is 2+2?",
				"plugin_id":      "builtin.objective",
				"plugin_version": "1.0.0",
				"draft_config":   sampleValidObjectiveSingleConfig(),
				"points":         10,
			},
			{
				"member_id":      "inline_q2",
				"title":          "Inline Q2 Broken",
				"statement_md":   "Broken answer key",
				"plugin_id":      "builtin.objective",
				"plugin_version": "1.0.0",
				"draft_config":   invalidObjCfg,
				"points":         10,
			},
		},
	})
	var inlineCreated struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
			GroupMembers []struct {
				MemberID              string `json:"member_id"`
				SourceProblemID       string `json:"source_problem_id"`
				SourceVisibilityScope string `json:"source_visibility_scope"`
				SourceStatementMD     string `json:"source_statement_md"`
				NeedsInlinePublish    bool   `json:"needs_inline_publish"`
			} `json:"group_members"`
		} `json:"problem"`
		CreatedMemberIDs []string `json:"created_member_ids"`
	}
	_ = json.NewDecoder(createInlineResp.Body).Decode(&inlineCreated)
	createInlineResp.Body.Close()
	if createInlineResp.StatusCode != http.StatusCreated {
		t.Fatalf("create inline members failed: %d", createInlineResp.StatusCode)
	}
	if len(inlineCreated.CreatedMemberIDs) != 2 || len(inlineCreated.Problem.GroupMembers) != 2 {
		t.Fatalf("expected 2 created inline members, got %+v", inlineCreated)
	}
	q1ProbID := inlineCreated.Problem.GroupMembers[0].SourceProblemID
	q2ProbID := inlineCreated.Problem.GroupMembers[1].SourceProblemID
	if inlineCreated.Problem.GroupMembers[0].SourceVisibilityScope != "group_private" || !inlineCreated.Problem.GroupMembers[0].NeedsInlinePublish {
		t.Fatalf("expected group_private & needs_inline_publish=true, got %+v", inlineCreated.Problem.GroupMembers[0])
	}

	// Verify group_private inline problems do NOT appear in GET /api/v1/problems (even for admin).
	listProbResp := admin.DoJSON(t, http.MethodGet, "/api/v1/problems", nil)
	var listProbBody struct {
		Problems []struct {
			ID string `json:"id"`
		} `json:"problems"`
	}
	_ = json.NewDecoder(listProbResp.Body).Decode(&listProbBody)
	listProbResp.Body.Close()
	for _, p := range listProbBody.Problems {
		if p.ID == q1ProbID || p.ID == q2ProbID {
			t.Fatalf("group_private inline problem %s leaked into public library list", p.ID)
		}
	}

	// Attempt to make group_private problem public before promotion -> must be rejected (400).
	pubVisResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+q1ProbID, map[string]any{
		"visibility": "public",
	})
	pubVisResp.Body.Close()
	if pubVisResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when setting group_private visibility=public before promotion, got %d", pubVisResp.StatusCode)
	}

	// Atomic publish rollback: publishing group with broken Q2 must fail via Judge Node ValidateProblem
	// and leave ZERO revisions on Q1, Q2, or the group itself (and no G1000 slug consumed).
	failPubResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupBody.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": inlineCreated.Problem.DraftVersion,
	})
	var failPubBody struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.NewDecoder(failPubResp.Body).Decode(&failPubBody)
	failPubResp.Body.Close()
	if failPubResp.StatusCode != http.StatusBadRequest || failPubBody.Error.Code != "PROBLEM_CONFIG_INVALID" {
		t.Fatalf("expected 400 PROBLEM_CONFIG_INVALID on broken inline member publish, got %d %+v", failPubResp.StatusCode, failPubBody)
	}
	q1RevsResp := admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+q1ProbID+"/revisions", nil)
	var q1Revs struct {
		Revisions []any `json:"revisions"`
	}
	_ = json.NewDecoder(q1RevsResp.Body).Decode(&q1Revs)
	q1RevsResp.Body.Close()
	if len(q1Revs.Revisions) != 0 {
		t.Fatalf("expected 0 revisions on Q1 after atomic publish rollback, got %d", len(q1Revs.Revisions))
	}

	// Fix Q2's draft config and re-publish the group -> succeeds atomically!
	fixQ2Resp := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+q2ProbID, map[string]any{
		"title":        "Inline Q2 Fixed",
		"draft_config": sampleValidObjectiveSingleConfig(),
	})
	fixQ2Resp.Body.Close()
	if fixQ2Resp.StatusCode != http.StatusOK {
		t.Fatalf("fix Q2 draft failed: %d", fixQ2Resp.StatusCode)
	}

	// The group version is unchanged, but the author reviewed the broken second child.
	stale := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupBody.Problem.ID+"/publish", map[string]any{
		"expected_draft_version":   inlineCreated.Problem.DraftVersion,
		"expected_inline_versions": map[string]int64{"inline_q1": 1, "inline_q2": 1},
	})
	stale.Body.Close()
	if stale.StatusCode != http.StatusConflict {
		t.Fatalf("publishing a different child draft than reviewed: got %d, want conflict", stale.StatusCode)
	}

	okPubResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupBody.Problem.ID+"/publish", map[string]any{
		"expected_draft_version":   inlineCreated.Problem.DraftVersion,
		"expected_inline_versions": map[string]int64{"inline_q1": 1, "inline_q2": 2},
	})
	var okPubBody struct {
		Revision struct {
			ID           string `json:"id"`
			RevisionNo   int    `json:"revision_no"`
			GroupMembers []struct {
				MemberID               string `json:"member_id"`
				ChildProblemID         string `json:"child_problem_id"`
				ChildProblemRevisionID string `json:"child_problem_revision_id"`
			} `json:"group_members"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(okPubResp.Body).Decode(&okPubBody)
	okPubResp.Body.Close()
	if okPubResp.StatusCode != http.StatusCreated {
		t.Fatalf("atomic group publish failed: %d", okPubResp.StatusCode)
	}
	if okPubBody.Revision.RevisionNo != 1 {
		t.Fatalf("rejected publish consumed a revision: got %d", okPubBody.Revision.RevisionNo)
	}
	if len(okPubBody.Revision.GroupMembers) != 2 {
		t.Fatalf("expected 2 frozen group members, got %+v", okPubBody.Revision.GroupMembers)
	}
	q1RevID := okPubBody.Revision.GroupMembers[0].ChildProblemRevisionID

	// Verify student can read the published public group (receiving projected inline members without secrets),
	// but CANNOT directly access the group_private child URL, its revisions, or submit directly to it.
	seedResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{"username": "pg_inline_stu", "email": "pg_inline_stu@simulsys.local", "display_name": "PG Inline Stu", "password": "StudentPassword123!", "global_role": "student"},
		},
	})
	seedResp.Body.Close()
	if seedResp.StatusCode != http.StatusCreated {
		t.Fatalf("seed student failed: %d", seedResp.StatusCode)
	}
	stu := h.Login(t, "pg_inline_stu", "StudentPassword123!")
	stuGroupResp := stu.DoJSON(t, http.MethodGet, "/api/v1/problems/"+groupBody.Problem.ID, nil)
	var stuGroupBody map[string]any
	_ = json.NewDecoder(stuGroupResp.Body).Decode(&stuGroupBody)
	stuGroupResp.Body.Close()
	if stuGroupResp.StatusCode != http.StatusOK {
		t.Fatalf("student get public group failed: %d", stuGroupResp.StatusCode)
	}
	rawStuGroup, _ := json.Marshal(stuGroupBody)
	if !strings.Contains(string(rawStuGroup), "What is 2+2?") || !strings.Contains(string(rawStuGroup), "Alpha") {
		t.Fatalf("expected inline member public view inside group response, got %s", string(rawStuGroup))
	}
	if strings.Contains(string(rawStuGroup), "answer_key") || strings.Contains(string(rawStuGroup), "Secret explanation") {
		t.Fatalf("student group view leaked secret fields: %s", string(rawStuGroup))
	}

	for _, blockedPath := range []string{
		"/api/v1/problems/" + q1ProbID,
		"/api/v1/problems/" + q1ProbID + "/revisions",
		"/api/v1/problems/" + q1ProbID + "/revisions/" + q1RevID,
	} {
		r := stu.DoJSON(t, http.MethodGet, blockedPath, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for direct student access to %s, got %d", blockedPath, r.StatusCode)
		}
	}
	directSubResp := stu.DoJSON(t, http.MethodPost, "/api/v1/problems/"+q1ProbID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content":        map[string]any{"selected_option_id": "opt_a"},
		},
	})
	directSubResp.Body.Close()
	if directSubResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for direct student submission to group_private child, got %d", directSubResp.StatusCode)
	}
}

func TestPanel_ProblemGroup_Promote_And_UpstreamSync_OptimisticLock(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-promote-sync-node"
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerBuiltinGroupPlugins(t, admin)

	// Create a Problem Group and an inline objective member.
	gResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"problem_kind": "group",
		"title":        "Promote & Sync Group",
		"visibility":   "private",
	})
	var groupCreated struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(gResp.Body).Decode(&groupCreated)
	gResp.Body.Close()
	if gResp.StatusCode != http.StatusCreated {
		t.Fatalf("create group failed: %d", gResp.StatusCode)
	}

	inlineResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/inline-members", map[string]any{
		"expected_draft_version": groupCreated.Problem.DraftVersion,
		"items": []map[string]any{
			{
				"member_id":      "m_promote",
				"title":          "Promote Me Q1",
				"statement_md":   "Original stem v1",
				"plugin_id":      "builtin.objective",
				"plugin_version": "1.0.0",
				"draft_config":   sampleValidObjectiveSingleConfig(),
				"points":         10,
			},
		},
	})
	var inlineBody struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(inlineResp.Body).Decode(&inlineBody)
	inlineResp.Body.Close()
	if inlineResp.StatusCode != http.StatusCreated {
		t.Fatalf("create inline member failed: %d", inlineResp.StatusCode)
	}

	// Promote with stale draft_version -> 409 Conflict.
	stalePromote := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/members/m_promote/promote", map[string]any{
		"expected_draft_version": inlineBody.Problem.DraftVersion - 1,
		"visibility":             "public",
	})
	stalePromote.Body.Close()
	if stalePromote.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on stale promote draft_version, got %d", stalePromote.StatusCode)
	}

	// Promote m_promote to standalone public library Problem.
	promoteResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/members/m_promote/promote", map[string]any{
		"expected_draft_version": inlineBody.Problem.DraftVersion,
		"visibility":             "public",
	})
	var promoteBody struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
			GroupMembers []struct {
				MemberID               string `json:"member_id"`
				SourceProblemID        string `json:"source_problem_id"`
				SourceVisibilityScope  string `json:"source_visibility_scope"`
				PinnedSourceRevisionID string `json:"pinned_source_revision_id"`
				PinnedRevisionNo       int    `json:"pinned_revision_no"`
				HasUpstreamUpdate      bool   `json:"has_upstream_update"`
			} `json:"group_members"`
		} `json:"problem"`
		PromotedProblem struct {
			ID              string `json:"id"`
			Slug            string `json:"slug"`
			Visibility      string `json:"visibility"`
			VisibilityScope string `json:"visibility_scope"`
			DraftVersion    int64  `json:"draft_version"`
		} `json:"promoted_problem"`
	}
	_ = json.NewDecoder(promoteResp.Body).Decode(&promoteBody)
	promoteResp.Body.Close()
	if promoteResp.StatusCode != http.StatusOK {
		t.Fatalf("promote inline member failed: %d", promoteResp.StatusCode)
	}
	if promoteBody.PromotedProblem.VisibilityScope != "library" ||
		promoteBody.PromotedProblem.Visibility != "public" ||
		!strings.HasPrefix(promoteBody.PromotedProblem.Slug, "P") {
		t.Fatalf("unexpected promoted problem: %+v", promoteBody.PromotedProblem)
	}
	if len(promoteBody.Problem.GroupMembers) != 1 ||
		promoteBody.Problem.GroupMembers[0].SourceVisibilityScope != "library" ||
		promoteBody.Problem.GroupMembers[0].PinnedRevisionNo != 1 ||
		promoteBody.Problem.GroupMembers[0].HasUpstreamUpdate {
		t.Fatalf("unexpected group member after promotion: %+v", promoteBody.Problem.GroupMembers)
	}

	// Also append a second library problem so we can test single vs bulk sync.
	lib2ID, _, _ := createAndPublishAtomicProblem(t, admin, "Lib Q2 v1", "public", "builtin.subjective", sampleValidSubjectiveConfig())
	appendResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": promoteBody.Problem.DraftVersion,
		"members": []map[string]any{
			{"member_id": "m_lib2", "source_problem_id": lib2ID, "points": 20},
		},
	})
	var appendBody struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(appendResp.Body).Decode(&appendBody)
	appendResp.Body.Close()
	if appendResp.StatusCode != http.StatusOK {
		t.Fatalf("append lib2 failed: %d", appendResp.StatusCode)
	}

	// Publish v2 on both the promoted problem and lib2.
	updatedObjCfg := sampleValidObjectiveSingleConfig()
	updatedObjCfg["answer_key"] = "opt_b"
	upd1 := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+promoteBody.PromotedProblem.ID, map[string]any{
		"title":        "Promote Me Q1 v2",
		"statement_md": "Updated stem v2",
		"draft_config": updatedObjCfg,
	})
	var upd1Body struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(upd1.Body).Decode(&upd1Body)
	upd1.Body.Close()
	pub1v2 := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+promoteBody.PromotedProblem.ID+"/publish", map[string]any{
		"expected_draft_version": upd1Body.Problem.DraftVersion,
	})
	pub1v2.Body.Close()
	if pub1v2.StatusCode != http.StatusCreated {
		t.Fatalf("publish promoted v2 failed: %d", pub1v2.StatusCode)
	}

	upd2 := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+lib2ID, map[string]any{
		"title": "Lib Q2 v2",
	})
	var upd2Body struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(upd2.Body).Decode(&upd2Body)
	upd2.Body.Close()
	pub2v2 := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+lib2ID+"/publish", map[string]any{
		"expected_draft_version": upd2Body.Problem.DraftVersion,
	})
	pub2v2.Body.Close()
	if pub2v2.StatusCode != http.StatusCreated {
		t.Fatalf("publish lib2 v2 failed: %d", pub2v2.StatusCode)
	}

	// Fetch group draft -> both members must report has_upstream_update=true and upstream_changes.
	getGroup := admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+groupCreated.Problem.ID, nil)
	var groupDetail struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
			GroupMembers []struct {
				MemberID          string   `json:"member_id"`
				PinnedRevisionNo  int      `json:"pinned_revision_no"`
				LatestRevisionNo  int      `json:"latest_revision_no"`
				HasUpstreamUpdate bool     `json:"has_upstream_update"`
				UpstreamChanges   []string `json:"upstream_changes"`
				UpstreamDiff      *struct {
					PinnedTitle       string `json:"pinned_title"`
					LatestTitle       string `json:"latest_title"`
					PinnedStatementMD string `json:"pinned_statement_md"`
					LatestStatementMD string `json:"latest_statement_md"`
					ConfigChanged     bool   `json:"config_changed"`
				} `json:"upstream_diff"`
			} `json:"group_members"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(getGroup.Body).Decode(&groupDetail)
	getGroup.Body.Close()
	if getGroup.StatusCode != http.StatusOK || len(groupDetail.Problem.GroupMembers) != 2 {
		t.Fatalf("unexpected group detail: %d %+v", getGroup.StatusCode, groupDetail)
	}
	m0 := groupDetail.Problem.GroupMembers[0]
	if !m0.HasUpstreamUpdate || m0.PinnedRevisionNo != 1 || m0.LatestRevisionNo != 2 {
		t.Fatalf("expected m_promote v1->v2 update, got %+v", m0)
	}
	for _, wantDiff := range []string{"title", "statement", "config"} {
		if !slices.Contains(m0.UpstreamChanges, wantDiff) {
			t.Fatalf("expected upstream_changes to contain %q, got %v", wantDiff, m0.UpstreamChanges)
		}
	}
	if m0.UpstreamDiff == nil ||
		m0.UpstreamDiff.PinnedTitle != "Promote Me Q1" ||
		m0.UpstreamDiff.LatestTitle != "Promote Me Q1 v2" ||
		m0.UpstreamDiff.PinnedStatementMD != "Original stem v1" ||
		m0.UpstreamDiff.LatestStatementMD != "Updated stem v2" ||
		!m0.UpstreamDiff.ConfigChanged {
		t.Fatalf("unexpected upstream_diff for m_promote: %+v", m0.UpstreamDiff)
	}

	// Stale draft_version on sync -> 409 Conflict.
	staleSync := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/members/sync", map[string]any{
		"expected_draft_version": groupDetail.Problem.DraftVersion - 1,
		"member_ids":             []string{"m_promote"},
	})
	staleSync.Body.Close()
	if staleSync.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on stale sync draft_version, got %d", staleSync.StatusCode)
	}

	// Single-member sync (m_promote only).
	syncOne := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/members/sync", map[string]any{
		"expected_draft_version": groupDetail.Problem.DraftVersion,
		"member_ids":             []string{"m_promote"},
	})
	var syncOneBody struct {
		SyncedCount int `json:"synced_count"`
		Problem     struct {
			DraftVersion int64 `json:"draft_version"`
			GroupMembers []struct {
				MemberID          string `json:"member_id"`
				PinnedRevisionNo  int    `json:"pinned_revision_no"`
				HasUpstreamUpdate bool   `json:"has_upstream_update"`
			} `json:"group_members"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(syncOne.Body).Decode(&syncOneBody)
	syncOne.Body.Close()
	if syncOne.StatusCode != http.StatusOK || syncOneBody.SyncedCount != 1 {
		t.Fatalf("single sync failed: %d %+v", syncOne.StatusCode, syncOneBody)
	}
	if syncOneBody.Problem.GroupMembers[0].HasUpstreamUpdate || syncOneBody.Problem.GroupMembers[0].PinnedRevisionNo != 2 {
		t.Fatalf("expected m_promote synced to v2, got %+v", syncOneBody.Problem.GroupMembers[0])
	}
	if !syncOneBody.Problem.GroupMembers[1].HasUpstreamUpdate || syncOneBody.Problem.GroupMembers[1].PinnedRevisionNo != 1 {
		t.Fatalf("expected m_lib2 still at v1, got %+v", syncOneBody.Problem.GroupMembers[1])
	}

	// Bulk sync remaining members (empty member_ids).
	syncAll := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/members/sync", map[string]any{
		"expected_draft_version": syncOneBody.Problem.DraftVersion,
	})
	var syncAllBody struct {
		SyncedCount int `json:"synced_count"`
		Problem     struct {
			GroupMembers []struct {
				MemberID          string `json:"member_id"`
				PinnedRevisionNo  int    `json:"pinned_revision_no"`
				HasUpstreamUpdate bool   `json:"has_upstream_update"`
			} `json:"group_members"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(syncAll.Body).Decode(&syncAllBody)
	syncAll.Body.Close()
	if syncAll.StatusCode != http.StatusOK || syncAllBody.SyncedCount != 1 {
		t.Fatalf("bulk sync failed: %d %+v", syncAll.StatusCode, syncAllBody)
	}
	for _, m := range syncAllBody.Problem.GroupMembers {
		if m.HasUpstreamUpdate || m.PinnedRevisionNo != 2 {
			t.Fatalf("expected all members synced to v2, got %+v", m)
		}
	}
}

func TestPanel_ProblemGroup_PromoteConcurrentChildDraftConflict(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-promote-race-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerBuiltinGroupPlugins(t, admin)

	// Create Problem Group + inline objective member, then publish the group so the inline child
	// already has a matching published revision (needsPub == false during subsequent promote).
	gResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"problem_kind": "group",
		"title":        "Concurrent Promote Race Group",
		"visibility":   "private",
	})
	var groupCreated struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(gResp.Body).Decode(&groupCreated)
	gResp.Body.Close()
	if gResp.StatusCode != http.StatusCreated {
		t.Fatalf("create group failed: %d", gResp.StatusCode)
	}

	inlineResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/inline-members", map[string]any{
		"expected_draft_version": groupCreated.Problem.DraftVersion,
		"items": []map[string]any{
			{
				"member_id":      "m_race",
				"title":          "Already Published Inline Q1",
				"statement_md":   "Stem v1",
				"plugin_id":      "builtin.objective",
				"plugin_version": "1.0.0",
				"draft_config":   sampleValidObjectiveSingleConfig(),
				"points":         10,
			},
		},
	})
	var inlineBody struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
			GroupMembers []struct {
				MemberID        string `json:"member_id"`
				SourceProblemID string `json:"source_problem_id"`
			} `json:"group_members"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(inlineResp.Body).Decode(&inlineBody)
	inlineResp.Body.Close()
	if inlineResp.StatusCode != http.StatusCreated || len(inlineBody.Problem.GroupMembers) != 1 {
		t.Fatalf("create inline member failed: %d", inlineResp.StatusCode)
	}
	childID := inlineBody.Problem.GroupMembers[0].SourceProblemID

	pubResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": inlineBody.Problem.DraftVersion,
	})
	pubResp.Body.Close()
	if pubResp.StatusCode != http.StatusCreated {
		t.Fatalf("publish group failed: %d", pubResp.StatusCode)
	}

	// Hold a FOR UPDATE lock on the already-published inline child in a separate transaction.
	// PromoteGroupMember reads childSnapshot (MVCC, unblocked, needsPub == false), then blocks on
	// GetProblemForUpdateTx(childID) inside its transaction until we commit a concurrent draft bump.
	ctx := context.Background()
	tx, err := h.DB.Pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedVersion int64
	if err := tx.QueryRow(ctx, `SELECT draft_version FROM problems WHERE id = $1 FOR UPDATE`, childID).Scan(&lockedVersion); err != nil {
		t.Fatalf("lock child row: %v", err)
	}

	type promoteOutcome struct {
		status int
		code   string
	}
	done := make(chan promoteOutcome, 1)
	go func() {
		resp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupCreated.Problem.ID+"/group/members/m_race/promote", map[string]any{
			"visibility": "public",
		})
		var errBody struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		resp.Body.Close()
		done <- promoteOutcome{status: resp.StatusCode, code: errBody.Error.Code}
	}()

	// Wait until PromoteGroupMember has read the snapshot and is queued on the child row lock.
	time.Sleep(150 * time.Millisecond)

	if _, err := tx.Exec(ctx, `UPDATE problems SET title = 'Concurrent Unvalidated Edit', draft_version = draft_version + 1 WHERE id = $1`, childID); err != nil {
		t.Fatalf("concurrent child update: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit concurrent child update: %v", err)
	}

	outcome := <-done
	if outcome.status != http.StatusConflict || outcome.code != "DRAFT_VERSION_CONFLICT" {
		t.Fatalf("expected 409 DRAFT_VERSION_CONFLICT on concurrent child edit, got %d (%q)", outcome.status, outcome.code)
	}

	// Verify child was NOT promoted.
	var scope string
	if err := h.DB.Pool.QueryRow(ctx, `SELECT visibility_scope FROM problems WHERE id = $1`, childID).Scan(&scope); err != nil {
		t.Fatalf("query child scope: %v", err)
	}
	if scope != "group_private" {
		t.Fatalf("expected child to remain group_private after conflict, got %q", scope)
	}
}
