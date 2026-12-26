package cache

import (
	"testing"
	"time"
)

func TestTTLCacheGetSet(t *testing.T) {
	c := NewTTLCache[int](time.Minute)
	now := time.Now()

	c.Set("k", 42, now)
	v, ok := c.Get("k", now.Add(30*time.Second))
	if !ok || v != 42 {
		t.Fatalf("got (%d, %v)", v, ok)
	}
}

func TestTTLCacheExpiry(t *testing.T) {
	c := NewTTLCache[int](time.Second)
	now := time.Now()
	c.Set("k", 1, now)

	_, ok := c.Get("k", now.Add(2*time.Second))
	if ok {
		t.Fatalf("expected expired")
	}
}

func TestTTLCacheDeleteAndClear(t *testing.T) {
	c := NewTTLCache[int](time.Minute)
	now := time.Now()
	c.Set("a", 1, now)
	c.Set("b", 2, now)

	c.Delete("a")
	if _, ok := c.Get("a", now); ok {
		t.Fatal("删除后不应仍命中缓存")
	}
	if v, ok := c.Get("b", now); !ok || v != 2 {
		t.Fatalf("删除其它键不应影响 b，got=(%d,%v)", v, ok)
	}

	c.Clear()
	if _, ok := c.Get("b", now); ok {
		t.Fatal("清空后不应仍命中缓存")
	}
}
