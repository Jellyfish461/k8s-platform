package ruleset

import "testing"

var errInvalidCondition = errorString("invalid condition")

type errorString string

func (err errorString) Error() string { return string(err) }

type condition struct {
	Conditions[condition]
	Name string
}

func TestConditionsValidateAndMatchRecursively(t *testing.T) {
	leaf := condition{Name: "target"}
	missing := condition{Name: ""}
	root := condition{Conditions: Conditions[condition]{All: []condition{
		{Conditions: Conditions[condition]{Any: []condition{leaf, missing}}},
	}}}
	validateLeaf := func(value condition, _ string) error {
		if value.Name == "" {
			return errInvalidCondition
		}
		return nil
	}
	conditions := func(value condition) Conditions[condition] { return value.Conditions }
	hasLeaf := func(condition) bool { return true }
	if err := ValidateConditions(root, "match", conditions, hasLeaf, validateLeaf); err == nil {
		t.Fatal("expected nested invalid condition")
	}
	valid := condition{Conditions: Conditions[condition]{All: []condition{leaf}}}
	if err := ValidateConditions(valid, "match", conditions, hasLeaf, validateLeaf); err != nil {
		t.Fatalf("validate nested conditions: %v", err)
	}
	if !MatchConditions(valid.Conditions, leaf, func(candidate, value condition) bool {
		return candidate.Name == value.Name
	}) {
		t.Fatal("expected recursive match")
	}
}
