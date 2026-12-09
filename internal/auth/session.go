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
)

func (m SessionMode) Valid() bool {
	switch m {
	case SessionModeChat, SessionModeDiagnose:
		return true
	default:
		return false
	}
}

type SessionIdentity struct {
	ConversationID string      `json:"conversation_id"`
	UserID         string      `json:"user_id"`
	Mode           SessionMode `json:"mode"`
}

type SessionClaims struct {
	ConversationID string      `json:"conversation_id"`
	UserID         string      `json:"user_id"`
	Mode           SessionMode `json:"mode"`
	jwt.RegisteredClaims
}

type SessionSigner struct {
	secret []byte
	issuer string
	ttl    time.Duration
	now    func() time.Time
}

func NewSessionSigner(secret, issuer string, ttl time.Duration) (*SessionSigner, error) {
	if len(secret) < 32 {
		return nil, errors.New("session token secret must contain at least 32 characters")
	}
	if issuer == "" {
		return nil, errors.New("session token issuer is required")
	}
	if ttl == 0 {
		return nil, errors.New("session token TTL is required")
	}
	return &SessionSigner{
		secret: []byte(secret),
		issuer: issuer,
		ttl:    ttl,
		now:    time.Now,
	}, nil
}

func (s *SessionSigner) Sign(identity SessionIdentity) (string, time.Time, error) {
	if identity.ConversationID == "" {
		return "", time.Time{}, errors.New("conversation_id is required")
	}
	if identity.UserID == "" {
		return "", time.Time{}, errors.New("user_id is required")
	}
	if !identity.Mode.Valid() {
		return "", time.Time{}, fmt.Errorf("invalid session mode %q", identity.Mode)
	}

	now := s.now()
	expiresAt := now.Add(s.ttl)
	claims := SessionClaims{
		ConversationID: identity.ConversationID,
		UserID:         identity.UserID,
		Mode:           identity.Mode,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   identity.UserID,
			Issuer:    s.issuer,
			Audience:  jwt.ClaimStrings{SessionAudience},
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.secret)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, expiresAt, nil
}

func (s *SessionSigner) Verify(raw string) (SessionIdentity, error) {
	claims := &SessionClaims{}
	token, err := jwt.ParseWithClaims(
		raw,
		claims,
		func(token *jwt.Token) (any, error) {
			if token.Method != jwt.SigningMethodHS256 {
				return nil, ErrInvalidToken
			}
			return s.secret, nil
		},
		jwt.WithIssuer(s.issuer),
		jwt.WithAudience(SessionAudience),
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	)
	if err != nil || !token.Valid {
		return SessionIdentity{}, ErrInvalidToken
	}
	if claims.ConversationID == "" || claims.UserID == "" || !claims.Mode.Valid() {
		return SessionIdentity{}, ErrInvalidToken
	}
	return SessionIdentity{
		ConversationID: claims.ConversationID,
		UserID:         claims.UserID,
		Mode:           claims.Mode,
	}, nil
}
