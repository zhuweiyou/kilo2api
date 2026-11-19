package kilo

import (
	"context"
	"sync"
	"time"
)

const modelCacheTTL = 10 * time.Minute

// Catalog 缓存模型列表，并维护免费模型集合给闸门用。
type Catalog struct {
	mu        sync.RWMutex
	items     []map[string]any
	free      map[string]bool
	fetchedAt time.Time
}

func NewCatalog() *Catalog {
	return &Catalog{free: map[string]bool{}}
}

// Models 取模型列表；TTL 内复用，拉取失败回退旧值。
func (c *Catalog) Models(ctx context.Context, client *Client) ([]map[string]any, error) {
	c.mu.RLock()
	if c.items != nil && time.Since(c.fetchedAt) < modelCacheTTL {
		items := c.items
		c.mu.RUnlock()
		return items, nil
	}
	c.mu.RUnlock()

	body, err := client.Models(ctx)
	if err != nil {
		c.mu.RLock()
		cached := c.items
		c.mu.RUnlock()
		if cached != nil {
			return cached, nil
		}
		return nil, err
	}
	items, free, err := ParseModels(body)
	if err != nil {
		c.mu.RLock()
		cached := c.items
		c.mu.RUnlock()
		if cached != nil {
			return cached, nil
		}
		return nil, err
	}

	freeSet := make(map[string]bool, len(free))
	for _, id := range free {
		freeSet[id] = true
	}
	c.mu.Lock()
	c.items = items
	c.free = freeSet
	c.fetchedAt = time.Now()
	c.mu.Unlock()
	return items, nil
}

// IsFree 判断某个模型是否在上游 isFree 集合里。
func (c *Catalog) IsFree(model string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.free[model]
}
