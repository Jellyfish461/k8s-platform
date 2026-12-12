package ruleset

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type StringList []string

func (list *StringList) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		var single string
		if err := value.Decode(&single); err != nil {
			return err
		}
		*list = StringList{single}
		return nil
	}
	var values []string
	if err := value.Decode(&values); err != nil {
		return err
	}
	*list = values
	return nil
}

type Conditions[Self any] struct {
	All []Self
	Any []Self
}

func ValidateConditions[Self any](
	value Self,
	path string,
	conditions func(Self) Conditions[Self],
	hasLeaf func(Self) bool,
	validateLeaf func(Self, string) error,
) error {
	conditionsValue := conditions(value)
	groups := 0
	if len(conditionsValue.All) > 0 {
		groups++
		for index := range conditionsValue.All {
			if err := ValidateConditions(conditionsValue.All[index], fmt.Sprintf("%s.all[%d]", path, index), conditions, hasLeaf, validateLeaf); err != nil {
				return err
			}
		}
	}
	if len(conditionsValue.Any) > 0 {
		groups++
		for index := range conditionsValue.Any {
			if err := ValidateConditions(conditionsValue.Any[index], fmt.Sprintf("%s.any[%d]", path, index), conditions, hasLeaf, validateLeaf); err != nil {
				return err
			}
		}
	}
	if groups == 0 && !hasLeaf(value) {
		return fmt.Errorf("%s requires all/any or a leaf condition", path)
	}
	if groups == 0 {
		return validateLeaf(value, path)
	}
	if groups > 1 {
		return fmt.Errorf("%s cannot mix all and any", path)
	}
	return nil
}

func MatchConditions[Self, Value any](
	conditions Conditions[Self],
	value Value,
	matchLeaf func(Self, Value) bool,
) bool {
	if len(conditions.All) > 0 {
		for _, child := range conditions.All {
			if !matchLeaf(child, value) {
				return false
			}
		}
		return true
	}
	if len(conditions.Any) > 0 {
		for _, child := range conditions.Any {
			if matchLeaf(child, value) {
				return true
			}
		}
		return false
	}
	return true
}

func ValidateStringList(values []string, path, name string) error {
	for index, value := range values {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s.%s must not contain empty values", path, name)
		}
		values[index] = strings.TrimSpace(value)
	}
	return nil
}

func Contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func DecodeField(raw json.RawMessage, target any, name string) error {
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("%s is empty", name)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func DecodeArray(raw json.RawMessage, target any, name string) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("[]")
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func Seed[Rule Identifier, Record any](
	ctx context.Context,
	definitions fs.FS,
	label string,
	parse func([]byte) (Rule, error),
	buildRecord func(Rule, string, string) (Record, error),
	upsert func(context.Context, []Record) (int, error),
) (int, error) {
	if definitions == nil {
		return 0, fmt.Errorf("%s rule definitions are required", label)
	}
	entries, err := fs.ReadDir(definitions, ".")
	if err != nil {
		return 0, fmt.Errorf("read %s rule directory: %w", label, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return 0, fmt.Errorf("no %s rule YAML files found", label)
	}

	records := make([]Record, 0, len(names))
	seen := map[string]string{}
	for _, name := range names {
		data, err := fs.ReadFile(definitions, name)
		if err != nil {
			return 0, fmt.Errorf("read %s rule %s: %w", label, name, err)
		}
		rule, err := parse(data)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
		if previous, ok := seen[rule.RuleIdentifier()]; ok {
			return 0, fmt.Errorf("%s: rule id %s already used by %s", name, rule.RuleIdentifier(), previous)
		}
		seen[rule.RuleIdentifier()] = name
		record, err := buildRecord(rule, name, string(data))
		if err != nil {
			return 0, fmt.Errorf("%s: build %s rule record: %w", name, label, err)
		}
		records = append(records, record)
	}
	return upsert(ctx, records)
}

type Identifier interface {
	RuleIdentifier() string
}
