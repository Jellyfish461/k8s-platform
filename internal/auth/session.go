package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const SessionAudience = "mcp-server"

type SessionMode string

const (
	SessionModeChat     SessionMode = "chat"
	SessionModeDiagnose SessionMode = "diagnose"
	SessionModeResearch SessionMode = "research"
)

func (mode SessionMode) Valid() bool {
	switch mode {
	case SessionModeChat, SessionModeDiagnose, SessionModeResearch:
		return true
	default:
		return false
	}
}

func (mode SessionMode) ReadOnly() bool {
	return mode == SessionModeDiagnose || mode == SessionModeResearch
}

type SessionIdentity struct {
	ConversationID string       `json:"conversation_id"`
	UserID         string       `json:"user_id"`
	Mode           SessionMode  `json:"mode"`
	Scope          SessionScope `json:"scope,omitempty"`
}

type SessionScope struct {
	TargetID   string `json:"target_id,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	IncidentID string `json:"incident_id,omitempty"`
}

type SessionClaims struct {
	ConversationID string       `json:"conversation_id"`
	UserID         string       `json:"user_id"`
	Mode           SessionMode  `json:"mode"`
	Scope          SessionScope `json:"scope,omitempty"`
	jwt.RegisteredClaims
}

type SessionSigner struct {
	baseSigner
}

func NewSessionSigner(secret, issuer string, ttl time.Duration) (*SessionSigner, error) {
	base, err := newBaseSigner("session", secret, issuer, ttl)
	if err != nil {
		return nil, err
	}
	return &SessionSigner{baseSigner: base}, nil
}

func (signer *SessionSigner) Sign(identity SessionIdentity) (string, time.Time, error) {
	if identity.ConversationID == "" {
		return "", time.Time{}, errors.New("conversation_id is required")
	}
	if identity.UserID == "" {
		return "", time.Time{}, errors.New("user_id is required")
	}
	if !identity.Mode.Valid() {
		return "", time.Time{}, fmt.Errorf("invalid session mode %q", identity.Mode)
	}
	now := signer.now()
	claims := SessionClaims{
		ConversationID: identity.ConversationID,
		UserID:         identity.UserID,
		Mode:           identity.Mode,
		Scope:          identity.Scope,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   identity.UserID,
			Issuer:    signer.issuer,
			Audience:  jwt.ClaimStrings{SessionAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(signer.ttl)),
		},
	}
	return signer.sign(claims)
}

func (signer *SessionSigner) Verify(raw string) (SessionIdentity, error) {
	claims := &SessionClaims{}
	if err := signer.verify(raw, claims, jwt.WithAudience(SessionAudience)); err != nil {
		return SessionIdentity{}, err
	}
	if claims.ConversationID == "" || claims.UserID == "" || !claims.Mode.Valid() {
		return SessionIdentity{}, ErrInvalidToken
	}
	return SessionIdentity{
		ConversationID: claims.ConversationID,
		UserID:         claims.UserID,
		Mode:           claims.Mode,
		Scope:          claims.Scope,
	}, nil
}
