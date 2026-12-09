package rules

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"k8s-platform/internal/store"
)

type Rule struct {
	ID          string                  `yaml:"id" json:"id"`
	Name        string                  `yaml:"name" json:"name"`
	Description string                  `yaml:"description" json:"description,omitempty"`
	Enabled     *bool                   `yaml:"enabled" json:"enabled,omitempty"`
	Priority    int                     `yaml:"priority" json:"priority"`
	Match       MatchDefinition         `yaml:"match" json:"match"`
	Cause       string                  `yaml:"cause" json:"cause"`
	Confidence  float64                 `yaml:"confidence" json:"confidence"`
	Summary     string                  `yaml:"summary" json:"summary,omitempty"`
	Steps       []StepDefinition        `yaml:"steps" json:"steps,omitempty"`
	Remediation []RemediationDefinition `yaml:"remediation" json:"remediation,omitempty"`
	KBRefs      []string                `yaml:"kb_refs" json:"kb_refs,omitempty"`
}

type MatchDefinition struct {
	All             []MatchDefinition `yaml:"all" json:"all,omitempty"`
	Any             []MatchDefinition `yaml:"any" json:"any,omitempty"`
	AlertNames      StringList        `yaml:"alertname" json:"alertname,omitempty"`
	Labels          map[string]string `yaml:"labels" json:"labels,omitempty"`
	EventReason     StringList        `yaml:"event_reason" json:"event_reason,omitempty"`
	MessageContains StringList        `yaml:"message_contains" json:"message_contains,omitempty"`
	TargetTypes     StringList        `yaml:"target_type" json:"target_type,omitempty"`
	CheckItems      StringList        `yaml:"check_item" json:"check_item,omitempty"`
}

type StepDefinition struct {
	Title  string `yaml:"title" json:"title"`
	Detail string `yaml:"detail" json:"detail,omitempty"`
}

type RemediationDefinition struct {
	Title            string         `yaml:"title" json:"title"`
	Description      string         `yaml:"description" json:"description"`
	Tool             string         `yaml:"tool" json:"tool,omitempty"`
	Params           map[string]any `yaml:"params" json:"params,omitempty"`
	Risk             string         `yaml:"risk" json:"risk,omitempty"`
	RequiresApproval *bool          `yaml:"requires_approval" json:"requires_approval,omitempty"`
}

// StringList accepts both a YAML scalar and a sequence so short conditions stay readable.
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
	rule.Cause = strings.TrimSpace(rule.Cause)
	rule.Summary = strings.TrimSpace(rule.Summary)
	if rule.ID == "" {
		return errors.New("id is required")
	}
	if rule.Name == "" {
		return fmt.Errorf("rule %s: name is required", rule.ID)
	}
	if rule.Cause == "" {
		return fmt.Errorf("rule %s: cause is required", rule.ID)
	}
	if rule.Confidence < 0 || rule.Confidence > 1 {
		return fmt.Errorf("rule %s: confidence must be between 0 and 1", rule.ID)
	}
	if err := rule.Match.Validate("match"); err != nil {
		return fmt.Errorf("rule %s: %w", rule.ID, err)
	}
	for index := range rule.Steps {
		rule.Steps[index].Title = strings.TrimSpace(rule.Steps[index].Title)
		rule.Steps[index].Detail = strings.TrimSpace(rule.Steps[index].Detail)
		if rule.Steps[index].Title == "" {
			return fmt.Errorf("rule %s: steps[%d].title is required", rule.ID, index)
		}
	}
	for index := range rule.Remediation {
		remediation := &rule.Remediation[index]
		remediation.Title = strings.TrimSpace(remediation.Title)
		remediation.Description = strings.TrimSpace(remediation.Description)
		remediation.Tool = strings.TrimSpace(remediation.Tool)
		remediation.Risk = strings.TrimSpace(remediation.Risk)
		if remediation.Description == "" {
			return fmt.Errorf("rule %s: remediation[%d].description is required", rule.ID, index)
		}
		if remediation.Title == "" {
			remediation.Title = remediation.Description
		}
		if remediation.Tool == "" && (len(remediation.Params) > 0 || remediation.RequiresApproval != nil) {
			return fmt.Errorf("rule %s: remediation[%d] sets tool-only fields without tool", rule.ID, index)
		}
		if remediation.Tool != "" {
			if remediation.Risk == "" {
				remediation.Risk = "high_risk"
			}
			switch remediation.Risk {
			case "read", "write", "high_risk":
			default:
				return fmt.Errorf("rule %s: remediation[%d].risk must be read, write or high_risk", rule.ID, index)
			}
			if remediation.Risk != "read" && remediation.RequiresApproval != nil && !*remediation.RequiresApproval {
				return fmt.Errorf("rule %s: remediation[%d] write tools must require approval", rule.ID, index)
			}
		} else if remediation.Risk != "" {
			return fmt.Errorf("rule %s: remediation[%d].risk requires tool", rule.ID, index)
		}
	}
	for index := range rule.KBRefs {
		rule.KBRefs[index] = strings.TrimSpace(rule.KBRefs[index])
		if rule.KBRefs[index] == "" {
			return fmt.Errorf("rule %s: kb_refs[%d] must not be empty", rule.ID, index)
		}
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
	for _, value := range match.AlertNames {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s.alertname must not contain empty values", path)
		}
	}
	for _, value := range match.EventReason {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s.event_reason must not contain empty values", path)
		}
	}
	for _, value := range match.MessageContains {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s.message_contains must not contain empty values", path)
		}
	}
	for _, value := range match.TargetTypes {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s.target_type must not contain empty values", path)
		}
	}
	for _, value := range match.CheckItems {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s.check_item must not contain empty values", path)
		}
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
		len(match.Labels) > 0 ||
		len(match.EventReason) > 0 ||
		len(match.MessageContains) > 0 ||
		len(match.TargetTypes) > 0 ||
		len(match.CheckItems) > 0
}

func (match MatchDefinition) Matches(labels map[string]string) bool {
	if len(match.All) > 0 {
		for _, child := range match.All {
			if !child.Matches(labels) {
				return false
			}
		}
		return true
	}
	if len(match.Any) > 0 {
		for _, child := range match.Any {
			if child.Matches(labels) {
				return true
			}
		}
		return false
	}
	if len(match.AlertNames) > 0 && !contains(match.AlertNames, labels["alertname"]) {
		return false
	}
	if len(match.EventReason) > 0 && !contains(match.EventReason, labels["event_reason"]) {
		return false
	}
	if len(match.MessageContains) > 0 {
		matched := false
		for _, fragment := range match.MessageContains {
			if strings.Contains(labels["signal_message"], fragment) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(match.TargetTypes) > 0 && !contains(match.TargetTypes, labels["target_type"]) {
		return false
	}
	if len(match.CheckItems) > 0 && !contains(match.CheckItems, labels["check_item"]) {
		return false
	}
	for key, value := range match.Labels {
		if labels[key] != value {
			return false
		}
	}
	return true
}

func (rule Rule) Record(sourceFile string) (store.RuleRecord, error) {
	match, err := json.Marshal(rule.Match)
	if err != nil {
		return store.RuleRecord{}, err
	}
	stepsValue := rule.Steps
	if stepsValue == nil {
		stepsValue = []StepDefinition{}
	}
	steps, err := json.Marshal(stepsValue)
	if err != nil {
		return store.RuleRecord{}, err
	}
	remediationValue := rule.Remediation
	if remediationValue == nil {
		remediationValue = []RemediationDefinition{}
	}
	remediation, err := json.Marshal(remediationValue)
	if err != nil {
		return store.RuleRecord{}, err
	}
	kbRefsValue := rule.KBRefs
	if kbRefsValue == nil {
		kbRefsValue = []string{}
	}
	kbRefs, err := json.Marshal(kbRefsValue)
	if err != nil {
		return store.RuleRecord{}, err
	}
	return store.RuleRecord{
		ID:          rule.ID,
		Name:        rule.Name,
		Description: rule.Description,
		Enabled:     rule.EnabledValue(),
		Priority:    rule.Priority,
		Match:       match,
		Cause:       rule.Cause,
		Confidence:  rule.Confidence,
		Summary:     rule.Summary,
		Steps:       steps,
		Remediation: remediation,
		KBRefs:      kbRefs,
		SourceFile:  sourceFile,
	}, nil
}

func RuleFromRecord(record store.RuleRecord) (Rule, error) {
	enabled := record.Enabled
	rule := Rule{
		ID:          record.ID,
		Name:        record.Name,
		Description: record.Description,
		Enabled:     &enabled,
		Priority:    record.Priority,
		Cause:       record.Cause,
		Confidence:  record.Confidence,
		Summary:     record.Summary,
	}
	if err := decodeRecordField(record.Match, &rule.Match, "match"); err != nil {
		return Rule{}, fmt.Errorf("rule %s: %w", record.ID, err)
	}
	if err := decodeRecordArray(record.Steps, &rule.Steps, "steps"); err != nil {
		return Rule{}, fmt.Errorf("rule %s: %w", record.ID, err)
	}
	if err := decodeRecordArray(record.Remediation, &rule.Remediation, "remediation"); err != nil {
		return Rule{}, fmt.Errorf("rule %s: %w", record.ID, err)
	}
	if err := decodeRecordArray(record.KBRefs, &rule.KBRefs, "kb_refs"); err != nil {
		return Rule{}, fmt.Errorf("rule %s: %w", record.ID, err)
	}
	if err := rule.Validate(); err != nil {
		return Rule{}, err
	}
	return rule, nil
}

func decodeRecordField(raw json.RawMessage, target any, name string) error {
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("%s is empty", name)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func decodeRecordArray(raw json.RawMessage, target any, name string) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("[]")
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	return nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
