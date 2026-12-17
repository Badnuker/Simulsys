package service

import (
	"encoding/json"
	"testing"

	"simulsys/internal/shared/builtinmanifests"
)

func TestPluginManifest_SupportsInlineGroupAuthoring(t *testing.T) {
	t.Parallel()

	var objManifest PluginManifest
	if err := json.Unmarshal(builtinmanifests.ObjectiveJSON(), &objManifest); err != nil {
		t.Fatalf("unmarshal builtin.objective: %v", err)
	}
	if !objManifest.SupportsInlineGroupAuthoring() {
		t.Fatalf("expected builtin.objective to support inline group authoring")
	}

	var saManifest PluginManifest
	if err := json.Unmarshal(builtinmanifests.ShortAnswerJSON(), &saManifest); err != nil {
		t.Fatalf("unmarshal builtin.short_answer: %v", err)
	}
	if !saManifest.SupportsInlineGroupAuthoring() {
		t.Fatalf("expected builtin.short_answer to support inline group authoring")
	}

	cases := []struct {
		name     string
		manifest PluginManifest
		want     bool
	}{
		{
			name: "third_party_lightweight_form_rejected_without_hardcoding",
			manifest: PluginManifest{
				PluginID: "plugin.verilog_sim",
				UISchema: json.RawMessage(`{"problem_editor":{"widget":"form"}}`),
			},
			want: false,
		},
		{
			name: "builtin_requiring_dataset_rejected",
			manifest: PluginManifest{
				PluginID: "builtin.heavy_dataset",
				UISchema: json.RawMessage(`{"problem_editor":{"widget":"form","requires_dataset":true}}`),
			},
			want: false,
		},
		{
			name: "builtin_with_inline_authoring_false_rejected",
			manifest: PluginManifest{
				PluginID: "builtin.no_inline",
				UISchema: json.RawMessage(`{"problem_editor":{"widget":"form","inline_authoring":false}}`),
			},
			want: false,
		},
		{
			name: "builtin_with_custom_problem_editor_slot_rejected",
			manifest: PluginManifest{
				PluginID: "builtin.custom_slot",
				UISchema: json.RawMessage(`{"problem_editor":{"widget":"form"}}`),
				UISlots:  json.RawMessage(`{"problem_editor":{"entry":"editor.html","mode":"replace"}}`),
			},
			want: false,
		},
		{
			name: "builtin_with_non_form_widget_rejected",
			manifest: PluginManifest{
				PluginID: "builtin.custom_widget",
				UISchema: json.RawMessage(`{"problem_editor":{"widget":"code_ide"}}`),
			},
			want: false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.manifest.SupportsInlineGroupAuthoring(); got != tc.want {
				t.Fatalf("SupportsInlineGroupAuthoring() = %v, want %v", got, tc.want)
			}
		})
	}
}
