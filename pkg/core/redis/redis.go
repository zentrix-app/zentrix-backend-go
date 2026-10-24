package redis

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisConfig defines connection options for Redis
type RedisConfig struct {
	Address         string `yaml:"address" json:"address"`
	Password        string `yaml:"password" json:"password"`
	DB              int    `yaml:"db" json:"db"`
	DialTimeout     string `yaml:"dialTimeout" json:"dialTimeout"`
	ReadTimeout     string `yaml:"readTimeout" json:"readTimeout"`
	WriteTimeout    string `yaml:"writeTimeout" json:"writeTimeout"`
	MaxActive       int    `yaml:"maxActive" json:"maxActive"`
}

// InitRedis connects to Redis and verifies with a ping
func InitRedis(cfg RedisConfig) (*redis.Client, error) {
	dialTimeout, _ := time.ParseDuration(cfg.DialTimeout)
	readTimeout, _ := time.ParseDuration(cfg.ReadTimeout)
	writeTimeout, _ := time.ParseDuration(cfg.WriteTimeout)

	if dialTimeout == 0 {
		dialTimeout = 5 * time.Second
	}
	if readTimeout == 0 {
		readTimeout = 3 * time.Second
	}
	if writeTimeout == 0 {
		writeTimeout = 3 * time.Second
	}
	if cfg.MaxActive <= 0 {
		cfg.MaxActive = 10
	}

	rdb := redis.NewClient(&redis.Options{
		Addr:         cfg.Address,
		Password:     cfg.Password,
		DB:           cfg.DB,
		DialTimeout:  dialTimeout,
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
		PoolSize:     cfg.MaxActive,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("ping redis at %s: %w", cfg.Address, err)
	}

	return rdb, nil
}

// CloseRedis safely closes the Redis client connection
func CloseRedis(rdb *redis.Client) error {
	if rdb != nil {
		return rdb.Close()
	}
	return nil
}
