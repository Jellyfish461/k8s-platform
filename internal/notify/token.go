package notify

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrInvalidToken = errors.New("invalid notification token")
	ErrExpiredToken = errors.New("expired notification token")
)

type Claims struct {
	JTI         string `json:"jti"`
	OperationID string `json:"operation_id"`
	ApproverID  string `json:"approver_id"`
	Action      string `json:"action"`
	ExpiresAt   int64  `json:"exp"`
}

type TokenSigner struct {
	key []byte
	now func() time.Time
}

func NewTokenSigner(key string) (*TokenSigner, error) {
	if len(strings.TrimSpace(key)) < 16 {
		return nil, errors.New("notification token secret must be at least 16 characters")
	}
	return &TokenSigner{key: []byte(key), now: func() time.Time { return time.Now().UTC() }}, nil
}

func NewJTI() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate notification jti: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

func (signer *TokenSigner) Sign(claims Claims) (string, error) {
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("encode notification claims: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	signature := signer.sign(encoded)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func (signer *TokenSigner) Verify(token string) (Claims, error) {
	payloadPart, signaturePart, found := strings.Cut(strings.TrimSpace(token), ".")
	if !found || payloadPart == "" || signaturePart == "" {
		return Claims{}, ErrInvalidToken
	}
	signature, err := base64.RawURLEncoding.DecodeString(signaturePart)
	if err != nil || !hmac.Equal(signature, signer.sign(payloadPart)) {
		return Claims{}, ErrInvalidToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(payloadPart)
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Claims{}, ErrInvalidToken
	}
	if claims.JTI == "" || claims.OperationID == "" || claims.ApproverID == "" {
		return Claims{}, ErrInvalidToken
	}
	if claims.Action != "approve" && claims.Action != "reject" {
		return Claims{}, ErrInvalidToken
	}
	if signer.now().After(time.Unix(claims.ExpiresAt, 0)) {
		return Claims{}, ErrExpiredToken
	}
	return claims, nil
}

func (signer *TokenSigner) sign(payload string) []byte {
	mac := hmac.New(sha256.New, signer.key)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}
