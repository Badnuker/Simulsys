package oicases

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseDescriptor(t *testing.T) {
	for _, tc := range []struct {
		name, json string
		pairs      int
		want       string
	}{
		{"flat", `{"cases":[{"points":40},{"points":60,"visibility":"public"}]}`, 2, `"id":"2","input":"cases/2.in","output":"cases/2.out","visibility":"public","points":60`},
		{"grouped", `{"subtasks":[{"id":"a","points":5,"count":2},{"id":"b","points":15,"count":1,"scoring_mode":"sum","depends_on":["a"],"visibility":"after_close"}]}`, 3, `"id":"3","input":"cases/3.in","output":"cases/3.out","visibility":"after_close"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout, err := ParseDescriptor([]byte(tc.json), tc.pairs)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(layout)
			if err != nil || !strings.Contains(string(raw), tc.want) {
				t.Fatalf("got %s (%v), expected %s", raw, err, tc.want)
			}
		})
	}
}

func TestDescribeRoundTripPreservesMixedCaseVisibility(t *testing.T) {
	config := []byte(`{"subtasks":[{"id":"s","label":"Group","points":77,"visibility":"public","fail_fast":true,"cases":[{"id":"1","input":"cases/1.in","output":"cases/1.out"},{"id":"2","input":"cases/2.in","output":"cases/2.out","visibility":"hidden"}]}]}`)
	descriptor, err := Describe(config, 2)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := ParseDescriptor(descriptor, 2)
	if err != nil {
		t.Fatal(err)
	}
	var groups []struct {
		Points   float64   `json:"points"`
		FailFast bool      `json:"fail_fast"`
		Cases    []binding `json:"cases"`
	}
	if err := json.Unmarshal(layout["subtasks"], &groups); err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Points != 77 || !groups[0].FailFast || len(groups[0].Cases) != 2 ||
		groups[0].Cases[0].Visibility != "public" || groups[0].Cases[1].Visibility != "hidden" {
		t.Fatalf("scoring changed after export and reimport: %+v", groups)
	}
	if _, err := Describe(config, 1); err == nil {
		t.Fatal("export accepted missing case data")
	}
}

func TestRejectInvalidDescriptor(t *testing.T) {
	for _, tc := range []struct{ name, json string }{
		{"both", `{"cases":[{"points":1}],"subtasks":[]}`},
		{"empty", `{"cases":[]}`},
		{"wrong count", `{"cases":[{"points":1},{"points":2}]}`},
		{"duplicate key", `{"cases":[{"points":1,"points":2}]}`},
		{"unknown key", `{"cases":[{"points":1,"input":"x.in"}]}`},
		{"null", `{"cases":[{"points":1,"visibility":null}]}`},
		{"bad points", `{"cases":[{"points":0}]}`},
		{"bad visibility", `{"cases":[{"points":1,"visibility":"secret"}]}`},
		{"oversized count", `{"subtasks":[{"id":"a","count":10000000,"points":100}]}`},
		{"missing dependency", `{"subtasks":[{"id":"a","count":1,"points":1,"depends_on":["missing"]}]}`},
		{"cycle", `{"subtasks":[{"id":"a","count":1,"points":1,"depends_on":["a"]}]}`},
		{"trailing", `{"cases":[{"points":1}]} {}`},
		{"invalid UTF-8", "\xff"},
		{"size limit", strings.Repeat(" ", DescriptorLimit+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseDescriptor([]byte(tc.json), 1); err == nil {
				t.Fatal("invalid descriptor accepted")
			}
		})
	}
}
