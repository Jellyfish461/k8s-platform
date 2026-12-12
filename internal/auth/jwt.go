package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var ErrInvalidToken = errors.New("invalid token")

type Identity struct {
	UserID string `json:"user_id"`
	Email  string `json:"email"`
	Name   string `json:"name"`
	Role   Role   `json:"role"`
}

type Claims struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  Role   `json:"role"`
	jwt.RegisteredClaims
}

type Signer struct {
	baseSigner
}

func NewSigner(secret, issuer string, ttl time.Duration) (*Signer, error) {
	base, err := newBaseSigner("JWT", secret, issuer, ttl)
	if err != nil {
		return nil, err
	}
	return &Signer{baseSigner: base}, nil
}

func (signer *Signer) Sign(identity Identity) (string, time.Time, error) {
	if !identity.Role.Valid() {
		return "", time.Time{}, fmt.Errorf("invalid role %q", identity.Role)
	}
	now := signer.now()
	claims := Claims{
		Email: identity.Email,
		Name:  identity.Name,
		Role:  identity.Role,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   identity.UserID,
			Issuer:    signer.issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(signer.ttl)),
		},
	}
	return signer.sign(claims)
}

func (signer *Signer) Verify(raw string) (Identity, error) {
	claims := &Claims{}
	if err := signer.verify(raw, claims); err != nil {
		return Identity{}, err
	}
	if claims.Subject == "" || !claims.Role.Valid() {
		return Identity{}, ErrInvalidToken
	}
	return Identity{
		UserID: claims.Subject,
		Email:  claims.Email,
		Name:   claims.Name,
		Role:   claims.Role,
	}, nil
}
