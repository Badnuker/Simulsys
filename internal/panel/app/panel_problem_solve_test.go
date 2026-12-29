package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/testkit"
)

func TestPanel_ProblemSolveView_FrozenProjectionAndAccess(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerBuiltinGroupPlugins(t, admin)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})
	createPGTestUser(t, admin, "solve_author", "instructor", "AuthorPass123!")
	createPGTestUser(t, admin, "solve_student", "student", "StudentPass123!")
	author := h.Login(t, "solve_author", "AuthorPass123!")
	student := h.Login(t, "solve_student", "StudentPass123!")

	const problems = "/api/v1/problems/"
	choiceID, choiceRev, _ := createAndPublishAtomicProblem(t, author, "Choice", "private", "builtin.objective", sampleValidObjectiveSingleConfig())
	// Subjective problems require a stem, including when published for group use.
	created := scheduleJSON(t, author.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Essay", "plugin_id": "builtin.subjective", "plugin_version": "1.0.0", "draft_config": sampleValidSubjectiveConfig(),
	}), http.StatusCreated)
	essayID := created["problem"].(map[string]any)["id"].(string)
	responseJSON(t, author.DoJSON(t, http.MethodPost, problems+essayID+"/publish", nil), http.StatusBadRequest, nil)
	responseJSON(t, author.DoJSON(t, http.MethodPatch, problems+essayID, map[string]any{"statement_md": "Explain."}), http.StatusOK, nil)
	published := scheduleJSON(t, author.DoJSON(t, http.MethodPost, problems+essayID+"/publish", nil), http.StatusCreated)
	essayRev := published["revision"].(map[string]any)["id"].(string)
	groupID, groupRev := createAndPublishProblemGroup(t, author, "Published group", "Shared passage", "public", []map[string]any{
		{"member_id": "z", "source_problem_id": choiceID, "pinned_source_revision_id": choiceRev, "points": 7},
		{"member_id": "a", "source_problem_id": essayID, "pinned_source_revision_id": essayRev, "points": 3},
	})
	groupPath := problems + groupID
	groupRevisionPath := groupPath + "/revisions/" + groupRev
	choicePath := problems + choiceID
	choiceRevisionPath := choicePath + "/revisions/" + choiceRev
	responseJSON(t, author.DoJSON(t, http.MethodPatch, choicePath, map[string]any{
		"statement_md": "Unpublished stem", "draft_config": validObjectiveDraftConfig("4"),
	}), http.StatusOK, nil)
	responseJSON(t, author.DoJSON(t, http.MethodPatch, groupPath, map[string]any{
		"title": "Unpublished title", "statement_md": "Unpublished material",
	}), http.StatusOK, nil)
	responseJSON(t, author.DoJSON(t, http.MethodPut, groupPath+"/group/members", map[string]any{
		"members": []map[string]any{{"member_id": "a", "source_problem_id": essayID, "points": 55}},
	}), http.StatusOK, nil)

	for _, tc := range []struct {
		role       string
		client     *testkit.CookieClient
		maintainer bool
	}{{"admin", admin, true}, {"maintainer", author, true}, {"student", student, false}} {
		t.Run(tc.role, func(t *testing.T) {
			catalog := scheduleJSON(t, tc.client.DoJSON(t, http.MethodGet, "/api/v1/problems?view=solve", nil), http.StatusOK)
			var group, privateChoice map[string]any
			for _, row := range catalog["problems"].([]any) {
				item := row.(map[string]any)
				if item["statement_md"] != nil || item["latest_revision"] != nil || item["draft_config"] != nil || item["group_members"] != nil {
					t.Fatalf("practice list returned full question data for %v", item["id"])
				}
				switch item["id"] {
				case groupID:
					group = item
				case choiceID:
					privateChoice = item
				}
			}
			if (privateChoice != nil) != tc.maintainer || group["title"] != "Published group" || group["revision_no"] != float64(1) || group["latest_revision_id"] != groupRev {
				t.Fatalf("wrong practice catalog access or publication: %v", catalog)
			}
			composition := group["group_summary"].(map[string]any)
			if composition["member_count"] != float64(2) || composition["total_points"] != float64(10) || len(composition["plugin_breakdown"].([]any)) != 2 {
				t.Fatalf("practice catalog followed the draft instead of the frozen members: %v", composition)
			}

			body := scheduleJSON(t, tc.client.DoJSON(t, http.MethodGet, groupPath+"?view=solve", nil), http.StatusOK)
			p := body["problem"].(map[string]any)
			descriptors := p["ui_descriptors"].([]any)
			if len(descriptors) != 2 {
				t.Fatalf("expected one descriptor for each pinned type, got %d", len(descriptors))
			}
			for i, plugin := range []string{"builtin.objective", "builtin.subjective"} {
				meta := descriptors[i].(map[string]any)
				if meta["plugin_id"] != plugin || meta["requested_version"] != "1.0.0" || meta["answer_payload_schema"] == nil || meta["problem_config_schema"] != nil {
					t.Fatalf("invalid published UI metadata for %s: %v", plugin, meta)
				}
			}
			if p["is_maintainer"] != tc.maintainer || p["title"] != "Published group" || p["statement_md"] != "Shared passage" || p["latest_revision_id"] != groupRev || p["group_members"] != nil {
				t.Fatalf("wrong solve header or draft members exposed: %v", p)
			}
			summary := p["group_summary"].(map[string]any)
			rev := p["latest_revision"].(map[string]any)
			pinned := scheduleJSON(t, tc.client.DoJSON(t, http.MethodGet, groupRevisionPath+"?view=solve", nil), http.StatusOK)["revision"]
			if !reflect.DeepEqual(pinned, rev) {
				t.Fatalf("pinned group differs from the projected publication: %v", pinned)
			}
			members := rev["group_members"].([]any)
			if rev["id"] != groupRev || len(members) != 2 || summary["total_points"] != float64(10) {
				t.Fatalf("solve view followed the draft composition: %v", p)
			}
			first, second := members[0].(map[string]any), members[1].(map[string]any)
			if first["member_id"] != "z" || first["ordinal"] != float64(1) || first["child_problem_revision_id"] != choiceRev || first["statement_md"] != "Stem for Choice" || first["public_problem_config"].(map[string]any)["kind"] != "single_choice" ||
				second["member_id"] != "a" || second["ordinal"] != float64(2) || second["child_problem_revision_id"] != essayRev || second["statement_md"] != "Explain." || second["public_problem_config"].(map[string]any)["max_words"] != float64(500) {
				t.Fatalf("missing or reordered frozen member data: %v", members)
			}
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			text := string(raw)
			for _, forbidden := range []string{"Unpublished", "draft_config", "draft_version", `"problem_config"`, "answer_key", "explanation_md", "manual_grading", "reference_answer_md", "dataset_digest"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("solve view exposed %s: %s", forbidden, text)
				}
			}
		})
	}

	// Solve is also projected for a private atomic problem, without changing authoring access.
	responseJSON(t, student.DoJSON(t, http.MethodGet, choicePath+"?view=solve", nil), http.StatusForbidden, nil)
	solve := scheduleJSON(t, author.DoJSON(t, http.MethodGet, choicePath+"?view=solve", nil), http.StatusOK)["problem"].(map[string]any)
	latest := solve["latest_revision"].(map[string]any)
	ui := solve["ui_descriptors"].([]any)
	if len(ui) != 1 || ui[0].(map[string]any)["plugin_id"] != "builtin.objective" {
		t.Fatalf("missing single-question controls: %v", ui)
	}
	if solve["statement_md"] != "Stem for Choice" || solve["draft_config"] != nil || latest["problem_config"] != nil || latest["public_problem_config"].(map[string]any)["answer_key"] != nil {
		t.Fatalf("private solve view exposed draft or answers: %v", solve)
	}
	draft := scheduleJSON(t, author.DoJSON(t, http.MethodGet, choicePath, nil), http.StatusOK)["problem"].(map[string]any)
	if draft["statement_md"] != "Unpublished stem" || draft["draft_config"].(map[string]any)["answer_key"] != "4" {
		t.Fatalf("default authoring view lost draft: %v", draft)
	}
	responseJSON(t, student.DoJSON(t, http.MethodGet, choiceRevisionPath+"?view=solve", nil), http.StatusForbidden, nil)
	responseJSON(t, student.DoJSON(t, http.MethodGet, groupPath+"/revisions/"+choiceRev+"?view=solve", nil), http.StatusNotFound, nil)
	pinned := scheduleJSON(t, author.DoJSON(t, http.MethodGet, choiceRevisionPath+"?view=solve", nil), http.StatusOK)["revision"]
	if !reflect.DeepEqual(pinned, latest) {
		t.Fatalf("maintainer did not receive the private Problem's projected revision: %v", pinned)
	}
	full := scheduleJSON(t, author.DoJSON(t, http.MethodGet, choiceRevisionPath, nil), http.StatusOK)["revision"].(map[string]any)
	if full["problem_config"].(map[string]any)["answer_key"] != "opt_a" {
		t.Fatalf("maintainer lost the frozen answer key in the default view: %v", full)
	}
	for _, query := range []string{"?view=other", "?view=", "?view=solve&view=other", "?view=solve&view=solve"} {
		responseJSON(t, author.DoJSON(t, http.MethodGet, groupPath+query, nil), http.StatusBadRequest, nil)
		responseJSON(t, author.DoJSON(t, http.MethodGet, groupRevisionPath+query, nil), http.StatusBadRequest, nil)
	}
	responseJSON(t, author.DoJSON(t, http.MethodPost, groupRevisionPath+"/archive", nil), http.StatusOK, nil)
	for _, client := range []*testkit.CookieClient{author, student} {
		responseJSON(t, client.DoJSON(t, http.MethodGet, groupRevisionPath+"?view=solve", nil), http.StatusNotFound, nil)
	}
	archive := scheduleJSON(t, author.DoJSON(t, http.MethodGet, groupRevisionPath, nil), http.StatusOK)["revision"].(map[string]any)
	if archive["archived_at"] == nil {
		t.Fatalf("maintainer lost the archived revision in the default view: %v", archive)
	}
	catalog := scheduleJSON(t, author.DoJSON(t, http.MethodGet, "/api/v1/problems?view=solve", nil), http.StatusOK)
	for _, row := range catalog["problems"].([]any) {
		item := row.(map[string]any)
		if item["id"] == groupID && item["latest_revision_id"] != nil {
			t.Fatal("catalog still permits reusing an archived paper")
		}
	}
	archived := scheduleJSON(t, author.DoJSON(t, http.MethodGet, groupPath+"?view=solve", nil), http.StatusNotFound)
	if archived["error"].(map[string]any)["code"] != "NO_PUBLISHED_REVISION" {
		t.Fatalf("archived group should have no solvable publication: %v", archived)
	}
}

func TestPanel_ProblemRevisionSolveView_PinnedPluginConfig(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	manifest := probeStagedManifest("1.0.0")
	schema := manifest["problem_config_schema"].(map[string]any)
	schema["properties"].(map[string]any)["display"] = json.RawMessage(`{
		"type":"object", "x-student-visible":true,
		"properties":{
			"label":{"type":"string", "x-student-visible":true},
			"notes":{"type":"string"},
			"metadata":{"type":"object", "x-student-visible":true}
		}
	}`)
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": manifest}), http.StatusCreated, nil)
	reg := pluginhost.NewRegistry([]string{probeStagedPluginID})
	reg.RegisterAvailable(&minimalStagedProbePlugin{})
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.EnabledPlugins = []string{probeStagedPluginID}
	}, nodeapp.WithPluginRegistry(reg))

	config := map[string]any{
		"expected": "42",
		"display": map[string]any{
			"label": "First", "notes": "Private guidance", "metadata": map[string]any{"solution": "Private solution"},
		},
	}
	id, first, _ := createAndPublishAtomicProblem(t, admin, "Probe", "private", probeStagedPluginID, config)
	path := "/api/v1/problems/" + id
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, path, map[string]any{
		"statement_md": "New stem", "draft_config": map[string]any{"expected": "12", "display": map[string]any{"label": "Second"}},
	}), http.StatusOK, nil)
	responseJSON(t, admin.DoJSON(t, http.MethodPost, path+"/publish", nil), http.StatusCreated, nil)

	pinned := path + "/revisions/" + first
	full := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, pinned, nil), http.StatusOK)["revision"].(map[string]any)
	if !reflect.DeepEqual(full["problem_config"], config) {
		t.Fatalf("expected full pinned config for the author, got %v", full)
	}
	rev := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, pinned+"?view=solve", nil), http.StatusOK)["revision"].(map[string]any)
	want := map[string]any{"display": map[string]any{"label": "First", "metadata": map[string]any{}}}
	if rev["id"] != first || rev["problem_id"] != id || rev["statement_md"] != "Stem for Probe" || rev["problem_config"] != nil || !reflect.DeepEqual(rev["public_problem_config"], want) {
		t.Fatalf("expected only marked fields from the pinned revision, got %v", rev)
	}
}

func TestPanel_ObjectiveStatementRequiredForNewRevisions(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.objective"} })

	missingStem := func(path string) string {
		t.Helper()
		resp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, path, nil), http.StatusBadRequest)
		failure := resp["error"].(map[string]any)
		if failure["code"] != "PROBLEM_CONFIG_INVALID" || !strings.Contains(failure["message"].(string), "statement_md") {
			t.Fatalf("expected a stem diagnostic on %s: %v", path, failure)
		}
		return failure["message"].(string)
	}
	created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Legacy question", "plugin_id": "builtin.objective", "plugin_version": "1.0.0",
		"draft_config": map[string]any{"kind": "fill_blank", "blanks": []map[string]any{{"blank_id": "b", "accepted_answers": []string{"Paris"}}}},
	}), http.StatusCreated)
	id := created["problem"].(map[string]any)["id"].(string)
	path := "/api/v1/problems/" + id
	missingStem(path + "/publish")
	unpublished := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, path+"?view=solve", nil), http.StatusNotFound)
	if unpublished["error"].(map[string]any)["code"] != "NO_PUBLISHED_REVISION" {
		t.Fatalf("unexpected error for draft-only problem: %v", unpublished)
	}

	// Seed a pre-rule revision, without rewriting any publication. It must remain pinnable and solvable.
	legacy := uuid.New()
	if _, err := h.DB.Pool.Exec(context.Background(), `
		WITH legacy AS (
			INSERT INTO problem_revisions (id, problem_id, revision_no, title, statement_md, plugin_id, plugin_version,
				problem_config_json, published_by, created_at, visibility)
			SELECT $1, id, 1, title, statement_md, plugin_id, plugin_version, draft_config_json, created_by, created_at, visibility
			FROM problems WHERE id = $2 RETURNING id, problem_id
		)
		UPDATE problems SET latest_revision_id = legacy.id FROM legacy WHERE problems.id = legacy.problem_id`, legacy, id); err != nil {
		t.Fatal(err)
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, path, map[string]any{"statement_md": " \t\n\u3000"}), http.StatusOK, nil)
	missingStem(path + "/publish")
	groupID, publishedID := createAndPublishProblemGroup(t, admin, "No shared material", "", "public", []map[string]any{
		{"member_id": "legacy", "source_problem_id": id, "pinned_source_revision_id": legacy, "points": 5},
	})
	group := "/api/v1/problems/" + groupID
	responseJSON(t, admin.DoJSON(t, http.MethodPost, group+"/group/inline-members", map[string]any{
		"items": []map[string]any{
			{"member_id": "ready", "statement_md": "Pick Alpha", "plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": sampleValidObjectiveSingleConfig(), "points": 2},
			{"member_id": "no_stem", "statement_md": "\t ", "plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": map[string]any{"kind": "true_false", "answer_key": false}, "points": 3},
		},
	}), http.StatusCreated, nil)
	missingStem(group + "/group/members/no_stem/promote")
	if message := missingStem(group + "/publish"); !strings.Contains(message, "no_stem") {
		t.Fatalf("bulk publish did not identify the failing member: %s", message)
	}
	current := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, group, nil), http.StatusOK)["problem"].(map[string]any)
	for _, m := range current["group_members"].([]any)[1:] {
		member := m.(map[string]any)
		if member["latest_source_revision_id"] != nil || member["source_visibility_scope"] != "group_private" {
			t.Fatalf("failed group publish or promotion partially committed: %v", member)
		}
	}
	solve := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, group+"?view=solve", nil), http.StatusOK)["problem"].(map[string]any)
	rev := solve["latest_revision"].(map[string]any)
	members := rev["group_members"].([]any)
	if rev["id"] != publishedID || len(members) != 1 || members[0].(map[string]any)["statement_md"] != "" {
		t.Fatalf("failed publish should leave the empty-stem legacy snapshot intact: %v", solve)
	}
	blanks := members[0].(map[string]any)["public_problem_config"].(map[string]any)["blanks"].([]any)
	if b := blanks[0].(map[string]any); b["blank_id"] != "b" || b["accepted_answers"] != nil {
		t.Fatalf("expected projected blank without accepted answers: %v", blanks)
	}
}
