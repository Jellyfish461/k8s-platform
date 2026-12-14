package store

import (
	"encoding/json"
	"fmt"
	"strings"
)

type ScopeRef struct {
	TargetID    string `json:"target_id,omitempty"`
	Environment string `json:"environment,omitempty"`
}

func (scope ScopeRef) Empty() bool {
	return strings.TrimSpace(scope.TargetID) == "" && strings.TrimSpace(scope.Environment) == ""
}

func (scope ScopeRef) Matches(targetID, environment string) bool {
	if scope.Empty() {
		return true
	}
	if value := strings.TrimSpace(scope.TargetID); value != "" {
		if value != strings.TrimSpace(targetID) {
			return false
		}
	}
	if value := strings.TrimSpace(scope.Environment); value != "" {
		if !strings.EqualFold(value, strings.TrimSpace(environment)) {
			return false
		}
	}
	return true
}

func decodeScope(raw []byte, scope *ScopeRef) error {
	if len(raw) == 0 {
		*scope = ScopeRef{}
		return nil
	}
	if err := json.Unmarshal(raw, scope); err != nil {
		return fmt.Errorf("decode scope: %w", err)
	}
	scope.TargetID = strings.TrimSpace(scope.TargetID)
	scope.Environment = strings.TrimSpace(scope.Environment)
	return nil
}
