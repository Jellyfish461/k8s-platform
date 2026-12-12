package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type baseSigner struct {
	secret []byte
	issuer string
	ttl    time.Duration
	now    func() time.Time
}

func newBaseSigner(kind, secret, issuer string, ttl time.Duration) (baseSigner, error) {
	if len(secret) < 32 {
		return baseSigner{}, errors.New(kind + " token secret must contain at least 32 characters")
	}
	if issuer == "" {
		return baseSigner{}, errors.New(kind + " token issuer is required")
	}
	if ttl == 0 {
		return baseSigner{}, errors.New(kind + " token TTL is required")
	}
	return baseSigner{
		secret: []byte(secret),
		issuer: issuer,
		ttl:    ttl,
		now:    time.Now,
	}, nil
}

func (signer baseSigner) sign(claims jwt.Claims) (string, time.Time, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(signer.secret)
	return signed, signer.now().Add(signer.ttl), err
}

func (signer baseSigner) verify(raw string, claims jwt.Claims, options ...jwt.ParserOption) error {
	options = append([]jwt.ParserOption{
		jwt.WithIssuer(signer.issuer),
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	}, options...)
	token, err := jwt.ParseWithClaims(raw, claims, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodHS256 {
			return nil, ErrInvalidToken
		}
		return signer.secret, nil
	}, options...)
	if err != nil || !token.Valid {
		return ErrInvalidToken
	}
	return nil
}
