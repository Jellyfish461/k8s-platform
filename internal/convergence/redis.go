package convergence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type FingerprintWindow struct {
	SignalID    string    `json:"signal_id"`
	IncidentID  string    `json:"incident_id,omitempty"`
	WindowStart time.Time `json:"window_start"`
	Count       int       `json:"count"`
}

type GroupWindow struct {
	IncidentID   string    `json:"incident_id"`
	LastSignalAt time.Time `json:"last_signal_at"`
}

type WindowStore interface {
	GetFingerprint(ctx context.Context, fingerprint string) (FingerprintWindow, bool, error)
	PutFingerprint(ctx context.Context, fingerprint string, window FingerprintWindow, ttl time.Duration) error
	DeleteFingerprint(ctx context.Context, fingerprint string) error

	GetGroup(ctx context.Context, groupKey string) (GroupWindow, bool, error)
	PutGroup(ctx context.Context, groupKey string, window GroupWindow, ttl time.Duration) error
	DeleteGroup(ctx context.Context, groupKey string) error
}

type RedisWindowStore struct {
	client redis.UniversalClient
}

func NewRedisWindowStore(client redis.UniversalClient) *RedisWindowStore {
	return &RedisWindowStore{client: client}
}

func (s *RedisWindowStore) GetFingerprint(ctx context.Context, fingerprint string) (FingerprintWindow, bool, error) {
	var window FingerprintWindow
	found, err := s.get(ctx, fingerprintKey(fingerprint), &window)
	return window, found, err
}

func (s *RedisWindowStore) PutFingerprint(ctx context.Context, fingerprint string, window FingerprintWindow, ttl time.Duration) error {
	return s.put(ctx, fingerprintKey(fingerprint), window, ttl)
}

func (s *RedisWindowStore) DeleteFingerprint(ctx context.Context, fingerprint string) error {
	return s.client.Del(ctx, fingerprintKey(fingerprint)).Err()
}

func (s *RedisWindowStore) GetGroup(ctx context.Context, groupKey string) (GroupWindow, bool, error) {
	var window GroupWindow
	found, err := s.get(ctx, groupWindowKey(groupKey), &window)
	return window, found, err
}

func (s *RedisWindowStore) PutGroup(ctx context.Context, groupKey string, window GroupWindow, ttl time.Duration) error {
	return s.put(ctx, groupWindowKey(groupKey), window, ttl)
}

func (s *RedisWindowStore) DeleteGroup(ctx context.Context, groupKey string) error {
	return s.client.Del(ctx, groupWindowKey(groupKey)).Err()
}

func (s *RedisWindowStore) get(ctx context.Context, key string, target any) (bool, error) {
	payload, err := s.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get convergence window %s: %w", key, err)
	}
	if err := json.Unmarshal(payload, target); err != nil {
		_ = s.client.Del(ctx, key).Err()
		return false, fmt.Errorf("decode convergence window %s: %w", key, err)
	}
	return true, nil
}

func (s *RedisWindowStore) put(ctx context.Context, key string, value any, ttl time.Duration) error {
	if ttl <= 0 {
		return s.client.Del(ctx, key).Err()
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode convergence window %s: %w", key, err)
	}
	if err := s.client.Set(ctx, key, payload, ttl).Err(); err != nil {
		return fmt.Errorf("set convergence window %s: %w", key, err)
	}
	return nil
}

func fingerprintKey(fingerprint string) string {
	return "k8s-platform:convergence:fingerprint:" + fingerprint
}

func groupWindowKey(groupKey string) string {
	return "k8s-platform:convergence:group:" + groupKey
}
