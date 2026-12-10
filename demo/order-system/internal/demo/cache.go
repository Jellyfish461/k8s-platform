package demo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrCacheMiss = redis.Nil

type CacheClient interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key string, value string, ttl time.Duration) error
	Ping(ctx context.Context) error
}

type RedisCache struct {
	client *redis.Client
}

func NewRedisCache(addr, password string, database int) *RedisCache {
	return &RedisCache{client: redis.NewClient(&redis.Options{
		Addr:         addr,
		Password:     password,
		DB:           database,
		DialTimeout:  3 * time.Second,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})}
}

func (cache *RedisCache) Get(ctx context.Context, key string) (string, error) {
	return cache.client.Get(ctx, key).Result()
}

func (cache *RedisCache) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	return cache.client.Set(ctx, key, value, ttl).Err()
}

func (cache *RedisCache) Ping(ctx context.Context) error {
	return cache.client.Ping(ctx).Err()
}

func ProductCacheKey(productID string) string {
	return "product:" + productID
}

func DecodeProduct(value string) (Product, error) {
	var product Product
	err := json.Unmarshal([]byte(value), &product)
	if err != nil {
		return Product{}, err
	}
	if product.ID == "" || product.Name == "" || product.PriceCents <= 0 {
		return Product{}, errors.New("cached product is incomplete")
	}
	return product, nil
}
