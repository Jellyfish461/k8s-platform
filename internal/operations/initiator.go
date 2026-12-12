package operations

import (
	"errors"
	"fmt"
	"strings"
)

type InitiatorKind string

const (
	InitiatorUser   InitiatorKind = "user"
	InitiatorAgent  InitiatorKind = "agent"
	InitiatorSystem InitiatorKind = "system"
)

var SystemInitiator = Initiator{Kind: InitiatorSystem}

type Initiator struct {
	Kind InitiatorKind
	ID   string
}

func UserInitiator(id string) Initiator {
	return Initiator{Kind: InitiatorUser, ID: id}
}

func AgentInitiator(conversationID string) Initiator {
	return Initiator{Kind: InitiatorAgent, ID: conversationID}
}

func ParseInitiator(value string) (Initiator, error) {
	switch {
	case value == string(InitiatorSystem):
		return SystemInitiator, nil
	case strings.HasPrefix(value, string(InitiatorUser)+":"):
		return Initiator{Kind: InitiatorUser, ID: strings.TrimPrefix(value, string(InitiatorUser)+":")}, nil
	case strings.HasPrefix(value, string(InitiatorAgent)+":"):
		return Initiator{Kind: InitiatorAgent, ID: strings.TrimPrefix(value, string(InitiatorAgent)+":")}, nil
	default:
		return Initiator{}, fmt.Errorf("invalid initiator %q", value)
	}
}

func (initiator Initiator) String() string {
	if initiator.Kind == InitiatorSystem {
		return string(InitiatorSystem)
	}
	return fmt.Sprintf("%s:%s", initiator.Kind, initiator.ID)
}

func (initiator Initiator) Valid() bool {
	switch initiator.Kind {
	case InitiatorSystem:
		return true
	case InitiatorUser, InitiatorAgent:
		return strings.TrimSpace(initiator.ID) != ""
	default:
		return false
	}
}

var ErrInvalidInitiator = errors.New("invalid initiator")
