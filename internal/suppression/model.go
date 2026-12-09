package suppression

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"k8s-platform/internal/store"
)

type Rule struct {
	ID          string          `yaml:"id" json:"id"`
	Name        string          `yaml:"name" json:"name"`
	Description string          `yaml:"description" json:"description,omitempty"`
	Enabled     *bool           `yaml:"enabled" json:"enabled,omitempty"`
	Priority    int             `yaml:"priority" json:"priority"`
	Trigger     MatchDefinition `yaml:"trigger" json:"trigger"`
	Target      MatchDefinition `yaml:"target" json:"target"`
	Scope       string          `yaml:"scope" json:"scope"`
	Reason      string          `yaml:"reason" json:"reason"`
}

type MatchDefinition struct {
	All               []MatchDefinition `yaml:"all" json:"all,omitempty"`
	Any               []MatchDefinition `yaml:"any" json:"any,omitempty"`
	AlertNames        StringList        `yaml:"alertname" json:"alertname,omitempty"`
	AlertNamePrefixes StringList        `yaml:"alertname_prefix" json:"alertname_prefix,omitempty"`
	EventReasons      StringList        `yaml:"event_reason" json:"event_reason,omitempty"`
	Kinds             StringList        `yaml:"kind" json:"kind,omitempty"`
	Labels            map[string]string `yaml:"labels" json:"labels,omitempty"`
}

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

func Parse(data []byte) (Rule, error) {
	var rule Rule
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&rule); err != nil {
		return Rule{}, err
	}
	if err := rule.Validate(); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

func (rule Rule) EnabledValue() bool {
	return rule.Enabled == nil || *rule.Enabled
}

func (rule *Rule) Validate() error {
	rule.ID = strings.TrimSpace(rule.ID)
	rule.Name = strings.TrimSpace(rule.Name)
	rule.Description = strings.TrimSpace(rule.Description)
	rule.Scope = strings.ToLower(strings.TrimSpace(rule.Scope))
	rule.Reason = strings.TrimSpace(rule.Reason)
	if rule.ID == "" {
		return errors.New("id is required")
	}
	if rule.Name == "" {
		return fmt.Errorf("suppression rule %s: name is required", rule.ID)
	}
	if rule.Reason == "" {
		return fmt.Errorf("suppression rule %s: reason is required", rule.ID)
	}
	if rule.Scope != "node" {
		return fmt.Errorf("suppression rule %s: scope must be node", rule.ID)
	}
	if err := rule.Trigger.Validate("trigger"); err != nil {
		return fmt.Errorf("suppression rule %s: %w", rule.ID, err)
	}
	if err := rule.Target.Validate("target"); err != nil {
		return fmt.Errorf("suppression rule %s: %w", rule.ID, err)
	}
	return nil
}

func (match MatchDefinition) Validate(path string) error {
	groups := 0
	if len(match.All) > 0 {
		groups++
		for index := range match.All {
			if err := match.All[index].Validate(fmt.Sprintf("%s.all[%d]", path, index)); err != nil {
				return err
			}
		}
	}
	if len(match.Any) > 0 {
		groups++
		for index := range match.Any {
			if err := match.Any[index].Validate(fmt.Sprintf("%s.any[%d]", path, index)); err != nil {
				return err
			}
		}
	}
	leaf := match.hasLeaf()
	switch {
	case groups == 0 && !leaf:
		return fmt.Errorf("%s requires all/any or a leaf condition", path)
	case groups > 1:
		return fmt.Errorf("%s cannot mix all and any", path)
	case groups > 0 && leaf:
		return fmt.Errorf("%s cannot mix a group with leaf conditions", path)
	}
	for _, values := range []struct {
		name  string
		items StringList
	}{
		{name: "alertname", items: match.AlertNames},
		{name: "alertname_prefix", items: match.AlertNamePrefixes},
		{name: "event_reason", items: match.EventReasons},
		{name: "kind", items: match.Kinds},
	} {
		for index := range values.items {
			values.items[index] = strings.TrimSpace(values.items[index])
			if values.items[index] == "" {
				return fmt.Errorf("%s.%s must not contain empty values", path, values.name)
			}
		}
	}
	for index := range match.Kinds {
		match.Kinds[index] = strings.ToLower(match.Kinds[index])
	}
	for key, value := range match.Labels {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s.labels must use non-empty keys and values", path)
		}
	}
	return nil
}

func (match MatchDefinition) hasLeaf() bool {
	return len(match.AlertNames) > 0 ||
		len(match.AlertNamePrefixes) > 0 ||
		len(match.EventReasons) > 0 ||
		len(match.Kinds) > 0 ||
		len(match.Labels) > 0
}

func (match MatchDefinition) Matches(signal store.Signal) bool {
	if len(match.All) > 0 {
		for _, child := range match.All {
			if !child.Matches(signal) {
				return false
			}
		}
		return true
	}
	if len(match.Any) > 0 {
		for _, child := range match.Any {
			if child.Matches(signal) {
				return true
			}
		}
		return false
	}

	labels := signalLabels(signal)
	if len(match.AlertNames) > 0 {
		if signal.Kind != "alert" || !contains(match.AlertNames, signal.Name) {
			return false
		}
	}
	if len(match.AlertNamePrefixes) > 0 {
		if signal.Kind != "alert" {
			return false
		}
		matched := false
		for _, prefix := range match.AlertNamePrefixes {
			if strings.HasPrefix(signal.Name, prefix) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(match.EventReasons) > 0 {
		if signal.Kind != "event" || !contains(match.EventReasons, signal.Name) {
			return false
		}
	}
	if len(match.Kinds) > 0 && !contains(match.Kinds, strings.ToLower(signal.Kind)) {
		return false
	}
	for key, value := range match.Labels {
		if labels[key] != value {
			return false
		}
	}
	return true
}

func (rule Rule) Record(sourceFile string) (store.SuppressionRuleRecord, error) {
	trigger, err := json.Marshal(rule.Trigger)
	if err != nil {
		return store.SuppressionRuleRecord{}, err
	}
	target, err := json.Marshal(rule.Target)
	if err != nil {
		return store.SuppressionRuleRecord{}, err
	}
	return store.SuppressionRuleRecord{
		ID:          rule.ID,
		Name:        rule.Name,
		Description: rule.Description,
		Enabled:     rule.EnabledValue(),
		Priority:    rule.Priority,
		Trigger:     trigger,
		Target:      target,
		Scope:       rule.Scope,
		Reason:      rule.Reason,
		SourceFile:  sourceFile,
	}, nil
}

func RuleFromRecord(record store.SuppressionRuleRecord) (Rule, error) {
	enabled := record.Enabled
	rule := Rule{
		ID:          record.ID,
		Name:        record.Name,
		Description: record.Description,
		Enabled:     &enabled,
		Priority:    record.Priority,
		Scope:       record.Scope,
		Reason:      record.Reason,
	}
	if err := decodeRuleField(record.Trigger, &rule.Trigger, "trigger"); err != nil {
		return Rule{}, fmt.Errorf("suppression rule %s: %w", record.ID, err)
	}
	if err := decodeRuleField(record.Target, &rule.Target, "target"); err != nil {
		return Rule{}, fmt.Errorf("suppression rule %s: %w", record.ID, err)
	}
	if err := rule.Validate(); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

func decodeRuleField(raw json.RawMessage, target any, name string) error {
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("%s is empty", name)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func signalLabels(signal store.Signal) map[string]string {
	labels := make(map[string]string, len(signal.Labels)+8)
	for key, value := range signal.Labels {
		labels[key] = value
	}
	setIfEmpty(labels, "node", signal.Node)
	setIfEmpty(labels, "namespace", signal.Namespace)
	setIfEmpty(labels, "workload", signal.Workload)
	setIfEmpty(labels, "pod", signal.Pod)
	setIfEmpty(labels, "target_id", signal.TargetID)
	setIfEmpty(labels, "signal_kind", signal.Kind)
	if signal.Kind == "alert" {
		setIfEmpty(labels, "alertname", signal.Name)
	}
	if signal.Kind == "event" {
		setIfEmpty(labels, "event_reason", signal.Name)
	}
	return labels
}

func setIfEmpty(labels map[string]string, key, value string) {
	if strings.TrimSpace(labels[key]) != "" {
		return
	}
	if value = strings.TrimSpace(value); value != "" {
		labels[key] = value
	}
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
