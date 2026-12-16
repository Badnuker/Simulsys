package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/testkit"
)

type stubCompiledPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	id      string
	version string
	mode    string
	caps    []string
}

func (p *stubCompiledPlugin) PluginID() string           { return p.id }
func (p *stubCompiledPlugin) Version() string            { return p.version }
func (p *stubCompiledPlugin) PluginAPIVersion() string   { return "v1" }
func (p *stubCompiledPlugin) ExecutionMode() string      { return p.mode }
func (p *stubCompiledPlugin) BaseCapabilities() []string { return p.caps }
func (p *stubCompiledPlugin) ValidateProblem(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}

func sampleObjectiveManifest(version string) map[string]any {
	return map[string]any{
		"plugin_id":          "builtin.objective",
		"version":            version,
		"plugin_api_version": "v1",
		"execution_mode":     "single_shot",
		"display_name":       "Objective Question",
		"base_capabilities":  []string{"plugin:builtin.objective@^1.0"},
		"problem_config_schema": map[string]any{
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"type":                 "object",
			"required":             []string{"kind"},
			"additionalProperties": false,
			"properties": map[string]any{
				"kind":   map[string]any{"type": "string", "enum": []string{"single_choice", "multi_choice", "true_false", "fill_blank"}, "x-student-visible": true},
				"points": map[string]any{"type": "number", "exclusiveMinimum": 0, "x-student-visible": true},
				"options": map[string]any{
					"type":              "array",
					"x-student-visible": true,
					"items": map[string]any{
						"type":     "object",
						"required": []string{"option_id", "content_md"},
						"properties": map[string]any{
							"option_id":  map[string]any{"type": "string", "minLength": 1, "x-student-visible": true},
							"content_md": map[string]any{"type": "string", "x-student-visible": true},
						},
					},
				},
				"partial_credit_mode": map[string]any{"type": "string", "enum": []string{"none", "proportional", "half_credit"}, "x-student-visible": true},
				"blanks": map[string]any{
					"type":              "array",
					"x-student-visible": true,
					"items": map[string]any{
						"type":     "object",
						"required": []string{"blank_id", "accepted_answers"},
						"properties": map[string]any{
							"blank_id":         map[string]any{"type": "string", "minLength": 1, "x-student-visible": true},
							"label":            map[string]any{"type": "string", "x-student-visible": true},
							"weight":           map[string]any{"type": "number", "exclusiveMinimum": 0, "x-student-visible": true},
							"case_insensitive": map[string]any{"type": "boolean", "x-student-visible": true},
							"trim_whitespace":  map[string]any{"type": "boolean", "x-student-visible": true},
							"accepted_answers": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string", "minLength": 1}},
						},
					},
				},
				"answer_key": map[string]any{
					"oneOf": []any{
						map[string]any{"type": "string"},
						map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						map[string]any{"type": "boolean"},
					},
				},
				"explanation_md":               map[string]any{"type": "string"},
				"show_explanation_in_practice": map[string]any{"type": "boolean"},
			},
		},
		"answer_payload_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
	}
}

func TestPanel_StagedDAGPublicationActivatesPlanEvaluation(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	manifest := sampleObjectiveManifest("1.0.0")
	manifest["execution_mode"] = "staged_dag"
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": manifest}),
		http.StatusCreated, nil)
	dispatches := make(chan *simulsysv1.DispatchWorkUnit, 4)
	h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName: "dag-plan-node", Capabilities: []string{"plugin:builtin.objective@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{{
			PluginId: "builtin.objective", Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "staged_dag", CircuitState: "closed",
		}},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) {
			dispatches <- req
		},
	})
	f := scheduleFixtureFor(h, admin)
	problem := f.publish(t, admin)
	var created map[string]any
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problem+"/submissions", assessmentAnswer("4")),
		http.StatusCreated, &created)
	req := scheduleReceive(t, dispatches)
	if req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN || req.GetExecutionClass() != simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT {
		t.Fatalf("expected initial lightweight PLAN work unit, got kind=%v class=%v", req.GetKind(), req.GetExecutionClass())
	}
}

func TestPanel_PluginManifestLifecycle_DualSideExplicitEnable_AndRBAC(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Import instructor and student users.
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "inst_p5", "email": "inst_p5@simulsys.local", "display_name": "Inst P5", "password": "InstPass123!", "global_role": "instructor"},
			{"username": "stu_p5", "email": "stu_p5@simulsys.local", "display_name": "Stu P5", "password": "StuPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import users failed: %d", imp.StatusCode)
	}
	instructor := h.Login(t, "inst_p5", "InstPass123!")
	student := h.Login(t, "stu_p5", "StuPass123!")

	// 1. Validation guards on Admin registration: bad plugin_api_version, bad Draft 2020-12 schema, bad SemVer.
	badAPI := sampleObjectiveManifest("1.0.0")
	badAPI["plugin_api_version"] = "v2"
	r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": badAPI})
	code := decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || code != httpapi.CodeValidationError {
		t.Fatalf("expected 400 VALIDATION_ERROR for plugin_api_version=v2, got %d %s", r.StatusCode, code)
	}

	badSchema := sampleObjectiveManifest("1.0.0")
	badSchema["problem_config_schema"] = map[string]any{"type": 12345}
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": badSchema})
	code = decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || code != httpapi.CodeValidationError {
		t.Fatalf("expected 400 VALIDATION_ERROR for invalid Draft 2020-12 schema, got %d %s", r.StatusCode, code)
	}

	badDraft := sampleObjectiveManifest("1.0.0")
	badDraft["problem_config_schema"] = map[string]any{"$schema": "http://json-schema.org/draft-04/schema#", "type": "object"}
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": badDraft})
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-2020-12 $schema, got %d", r.StatusCode)
	}

	// 2. Instructor & Student CANNOT register plugins (403).
	r = instructor.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for instructor registering plugin, got %d", r.StatusCode)
	}
	r = student.DoJSON(t, http.MethodGet, "/api/v1/plugins", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for student listing plugins, got %d", r.StatusCode)
	}

	// 3. Admin registers valid Plugin Manifest -> 201 Created, duplicate -> 409 CONFLICT.
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 registering valid plugin manifest, got %d", r.StatusCode)
	}
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 registering duplicate plugin manifest, got %d", r.StatusCode)
	}

	// 4. Admin disables plugin -> Instructor's read-only GET /api/v1/plugins hides disabled plugin, Admin still sees it.
	r = admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/plugins/builtin.objective/1.0.0", map[string]any{"enabled": false})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 disabling plugin, got %d", r.StatusCode)
	}

	listPlugins := func(c *testkit.CookieClient) []map[string]any {
		resp := c.DoJSON(t, http.MethodGet, "/api/v1/plugins", nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/v1/plugins failed: %d", resp.StatusCode)
		}
		var out struct {
			Plugins []map[string]any `json:"plugins"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out.Plugins
	}
	if got := listPlugins(instructor); len(got) != 0 {
		t.Fatalf("expected instructor to see 0 enabled plugins when disabled, got %d", len(got))
	}
	if got := listPlugins(admin); len(got) != 1 {
		t.Fatalf("expected admin to still see 1 plugin when disabled, got %d", len(got))
	}

	// Re-enable -> Instructor now sees it!
	r = admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/plugins/builtin.objective/1.0.0", map[string]any{"enabled": true})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 re-enabling plugin, got %d", r.StatusCode)
	}
	if got := listPlugins(instructor); len(got) != 1 {
		t.Fatalf("expected instructor to see 1 enabled plugin, got %d", len(got))
	}

	// 5. Judge Node side: compiled-in plugins are NOT auto-enabled or advertised unless explicitly configured!
	regEmpty := pluginhost.NewRegistry(nil)
	regEmpty.RegisterAvailable(&stubCompiledPlugin{
		id:      "builtin.objective",
		version: "1.0.0",
		mode:    "single_shot",
		caps:    []string{"plugin:builtin.objective@^1.0"},
	})
	// Node with NO EnabledPlugins MUST advertise 0 plugins and 0 plugin capabilities!
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-none-enabled"
		cfg.EnabledPlugins = nil
	}, nodeapp.WithPluginRegistry(regEmpty))

	waitEventually(t, 5*time.Second, func() bool {
		resp := instructor.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
			Plugins         []any    `json:"plugins"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&summary)
		if summary.OnlineNodeCount != 1 {
			return false
		}
		if len(summary.Plugins) != 0 || len(summary.Capabilities) != 0 {
			t.Errorf("node with empty EnabledPlugins MUST advertise 0 plugins/capabilities, got %+v", summary)
		}
		return true
	})

	reg := pluginhost.NewRegistry(nil) // available plugins compiled into binary
	reg.RegisterAvailable(&stubCompiledPlugin{
		id:      "builtin.objective",
		version: "1.0.0",
		mode:    "single_shot",
		caps:    []string{"plugin:builtin.objective@^1.0"},
	})
	reg.RegisterAvailable(&stubCompiledPlugin{
		id:      "builtin.short_answer",
		version: "1.0.0",
		mode:    "single_shot",
		caps:    []string{"plugin:builtin.short_answer@^1.0"},
	})

	// Start second Judge Node enabling ONLY builtin.objective (NOT builtin.short_answer).
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-explicit-enable"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	}, nodeapp.WithPluginRegistry(reg))

	waitEventually(t, 5*time.Second, func() bool {
		resp := instructor.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
			Plugins         []struct {
				PluginID string `json:"plugin_id"`
			} `json:"plugins"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&summary)
		if summary.OnlineNodeCount != 2 {
			return false
		}
		if len(summary.Plugins) != 1 || summary.Plugins[0].PluginID != "builtin.objective" {
			t.Errorf("expected ONLY explicitly enabled builtin.objective advertised, got %+v", summary.Plugins)
			return true
		}
		if !slices.Contains(summary.Capabilities, "plugin:builtin.objective@^1.0") {
			t.Errorf("expected capability plugin:builtin.objective@^1.0, got %+v", summary.Capabilities)
		}
		if slices.Contains(summary.Capabilities, "plugin:builtin.short_answer@^1.0") {
			t.Errorf("compiled-but-disabled builtin.short_answer MUST NOT be advertised in capabilities: %+v", summary.Capabilities)
		}
		return true
	})

	// 6. Admin uninstalls unreferenced plugin -> 200 OK & all 4 audit actions recorded!
	r = admin.DoJSON(t, http.MethodDelete, "/api/v1/admin/plugins/builtin.objective/1.0.0", nil)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 uninstalling plugin, got %d", r.StatusCode)
	}
	for _, action := range []string{"plugin.registered", "plugin.disabled", "plugin.enabled", "plugin.uninstalled"} {
		ar := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action="+action, nil)
		var ab struct {
			AuditLogs []map[string]any `json:"audit_logs"`
		}
		_ = json.NewDecoder(ar.Body).Decode(&ab)
		ar.Body.Close()
		if ar.StatusCode != http.StatusOK || len(ab.AuditLogs) == 0 {
			t.Fatalf("expected audit log entry for %q, got status=%d len=%d", action, ar.StatusCode, len(ab.AuditLogs))
		}
	}
}
