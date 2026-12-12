package oicases_test

import (
	"testing"

	"simulsys/oicases"
)

func TestValidatePaths(t *testing.T) {
	for _, paths := range [][]string{
		nil,
		{"checker.cpp", "include/grader.h", "tools/dataset.json.example"},
		{"cases/2.out", "cases/1.in", "spj/interactor.cpp", "cases/2.in", "cases/1.out"},
	} {
		if err := oicases.ValidatePaths(paths); err != nil {
			t.Errorf("valid dataset %q: %v", paths, err)
		}
	}
	for _, paths := range [][]string{
		{"1.in", "1.out"},
		{"cases/1.in", "cases/1.out", "data/old.ans"},
		{"cases/1.in", "cases/1.out", "data/nested.in"},
		{"cases/1.in", "cases/1.out", "dataset.json"},
		{"cases/1.in", "cases/1.out", "dataset.json/helper.cpp"},
		{"cases/1.in", "cases/1.out", "tools/dataset.json"},
		{"cases/1.in", "cases/1.out", "tools/DaTaSeT.JSON/helper.cpp"},
		{"cases/1.in", "cases/1.out", "leftover.OUT"},
		{"cases/1.in", "cases/1.out", "cases/checker.cpp"},
		{"cases/1.in", "cases/1.out", "cases/sub/2.out"},
		{"cases/1.in", "cases/1.ans"},
		{"cases/01.in", "cases/01.out"},
		{"cases/+1.in", "cases/+1.out"},
		{"cases/0.in", "cases/0.out"},
		{"cases/1.IN", "cases/1.OUT"},
		{"Cases/1.in", "Cases/1.out"},
		{"cases/1.in", "cases/1.in", "cases/1.out"},
		{"cases/1.out"},
		{"cases/1.in"},
		{"cases/1.in", "cases/1.out", "cases/3.in", "cases/3.out"},
		{"cases/999999999999999999999.in", "cases/999999999999999999999.out"},
	} {
		if err := oicases.ValidatePaths(paths); err == nil {
			t.Errorf("accepted malformed dataset %q", paths)
		}
	}
}
