package service

import (
	"testing"

	"simulsys/internal/panel/store"
)

func TestAssessmentAnswerComplete(t *testing.T) {
	blanks := `{"kind":"fill_blank","blanks":[{"blank_id":"a"},{"blank_id":"b"}]}`
	mixed := `{"answer_mode":"mixed","mixed_requirement":"both","min_words":2,"answer_template_md":"Proof"}`
	for _, tc := range []struct {
		name, widget, config, content string
		attached, want                bool
	}{
		{"false is an answer", "form", `{"kind":"true_false"}`, `{"boolean_answer":false}`, false, true},
		{"wrong blank does not fill a gap", "form", blanks, `{"blank_answers":{"a":"1","b":" ","c":"2"}}`, false, false},
		{"all blanks", "form", blanks, `{"blank_answers":{"b":"wrong","a":"1"}}`, false, true},
		{"template words excluded", "markdown_editor", mixed, `{"text":"Proof one"}`, true, false},
		{"required file missing", "markdown_editor", mixed, `{"text":"Proof one two"}`, false, false},
		{"mixed complete", "markdown_editor", mixed, `{"text":"Proof one two"}`, true, true},
		{"file alone", "markdown_editor", `{"answer_mode":"file"}`, `{}`, true, true},
		{"language alone", "code_editor", `{}`, `{"language":"go","program":"  "}`, false, false},
		{"custom code field", "code_editor", `{}`, `{"program":"func main(){}"}`, false, true},
		{"empty custom controls", "custom", `{}`, `{"choices":[],"fields":{}}`, false, false},
		{"zero value in custom controls", "custom", `{}`, `{"number":0}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := answerComplete(store.AssessmentAnswerPart{
				Widget: tc.widget, Layout: "objective_item", AnswerText: tc.widget == "markdown_editor", CodeField: "program",
				Config: []byte(tc.config), Content: []byte(tc.content), Attached: tc.attached,
			})
			if err != nil || got != tc.want {
				t.Fatalf("complete=%v, err=%v; want %v", got, err, tc.want)
			}
		})
	}
}
