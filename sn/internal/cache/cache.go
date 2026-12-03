package cache

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Cache provides Redis acceleration with automatic circuit-breaker fallback to SQL Cache.
type Cache struct {
	rdb            *redis.Client
	sqlDB          *sql.DB
	mu             sync.RWMutex
	fallbackActive bool
	lastCheck      time.Time
}

func New(redisURL string, sqlDB *sql.DB) *Cache {
	c := &Cache{sqlDB: sqlDB}
	if redisURL != "" {
		if opt, err := redis.ParseURL(redisURL); err == nil {
			opt.DialTimeout = 2 * time.Second
			opt.ReadTimeout = 2 * time.Second
			c.rdb = redis.NewClient(opt)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := c.rdb.Ping(ctx).Err(); err != nil {
				c.fallbackActive = true
				c.lastCheck = time.Now()
			}
		} else {
			c.fallbackActive = true
		}
	} else {
		c.fallbackActive = true
	}
	return c
}

func (c *Cache) IsFallbackActive() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fallbackActive || c.rdb == nil
}

func (c *Cache) Set(ctx context.Context, key, val string, ttl time.Duration) error {
	if !c.IsFallbackActive() {
		if err := c.rdb.Set(ctx, key, val, ttl).Err(); err == nil {
			return nil
		}
		c.tripFallback()
	}
	if c.sqlDB == nil {
		return nil
	}
	exp := time.Now().Add(ttl).Unix()
	_, err := c.sqlDB.ExecContext(ctx,
		`INSERT INTO sql_cache (cache_key, cache_value, expires_at) VALUES (?, ?, ?)
		 ON CONFLICT(cache_key) DO UPDATE SET cache_value = excluded.cache_value, expires_at = excluded.expires_at`,
		key, val, exp)
	return err
}

func (c *Cache) Get(ctx context.Context, key string) (string, bool) {
	if !c.IsFallbackActive() {
		val, err := c.rdb.Get(ctx, key).Result()
		if err == nil {
			return val, true
		}
		if err != redis.Nil {
			c.tripFallback()
		} else {
			return "", false
		}
	}
	if c.sqlDB == nil {
		return "", false
	}
	var val string
	var exp int64
	err := c.sqlDB.QueryRowContext(ctx, `SELECT cache_value, expires_at FROM sql_cache WHERE cache_key = ?`, key).Scan(&val, &exp)
	if err != nil || time.Now().Unix() > exp {
		return "", false
	}
	return val, true
}

// AllowRate enforces an IP sliding-window quota (default 30 req / 60s).
func (c *Cache) AllowRate(ctx context.Context, ip string, maxReq, windowSec int) (allowed bool, remaining int) {
	bucket := time.Now().Unix() / int64(windowSec)
	key := fmt.Sprintf("sn:rl:%s:%d", ip, bucket)

	if !c.IsFallbackActive() {
		cnt, err := c.rdb.Incr(ctx, key).Result()
		if err == nil {
			if cnt == 1 {
				_ = c.rdb.Expire(ctx, key, time.Duration(windowSec)*time.Second).Err()
			}
			if int(cnt) > maxReq {
				return false, 0
			}
			return true, maxReq - int(cnt)
		}
		c.tripFallback()
	}

	// SQL Cache fallback counter
	current := 0
	if raw, ok := c.Get(ctx, key); ok {
		current, _ = strconv.Atoi(raw)
	}
	current++
	_ = c.Set(ctx, key, strconv.Itoa(current), time.Duration(windowSec)*time.Second)
	if current > maxReq {
		return false, 0
	}
	return true, maxReq - current
}

func (c *Cache) tripFallback() {
	c.mu.Lock()
	c.fallbackActive = true
	c.lastCheck = time.Now()
	c.mu.Unlock()
}

func (c *Cache) Close() error {
	if c.rdb != nil {
		return c.rdb.Close()
	}
	return nil
}
