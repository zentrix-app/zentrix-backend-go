package redis

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

// Helper encapsulates common Redis cache patterns
type Helper struct {
	client *redis.Client
}

// NewHelper constructs a new Redis helper
func NewHelper(client *redis.Client) *Helper {
	return &Helper{client: client}
}

// Set stores a JSON-marshaled value with TTL
func (r *Helper) Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	jsonValue, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, key, jsonValue, ttl).Err()
}

// Get unmarshals a JSON string into dest
func (r *Helper) Get(ctx context.Context, key string, dest interface{}) error {
	val, err := r.client.Get(ctx, key).Result()
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(val), dest)
}

// Delete removes keys
func (r *Helper) Delete(ctx context.Context, keys ...string) error {
	return r.client.Del(ctx, keys...).Err()
}

// Exists checks if a key exists
func (r *Helper) Exists(ctx context.Context, key string) (bool, error) {
	result, err := r.client.Exists(ctx, key).Result()
	if err != nil {
		return false, err
	}
	return result > 0, nil
}

// SetNX sets a key if it does not exist (atomic lock/marker)
func (r *Helper) SetNX(ctx context.Context, key string, value interface{}, ttl time.Duration) (bool, error) {
	jsonValue, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	return r.client.SetNX(ctx, key, jsonValue, ttl).Result()
}

// Incr increments integer value of a key
func (r *Helper) Incr(ctx context.Context, key string) (int64, error) {
	return r.client.Incr(ctx, key).Result()
}

// IncrBy increments value by given amount
func (r *Helper) IncrBy(ctx context.Context, key string, value int64) (int64, error) {
	return r.client.IncrBy(ctx, key, value).Result()
}

// Expire sets expiration for a key
func (r *Helper) Expire(ctx context.Context, key string, ttl time.Duration) error {
	return r.client.Expire(ctx, key, ttl).Err()
}

// TTL returns remaining TTL for a key
func (r *Helper) TTL(ctx context.Context, key string) (time.Duration, error) {
	return r.client.TTL(ctx, key).Result()
}

// Client returns underlying redis.Client
func (r *Helper) Client() *redis.Client {
	return r.client
}
