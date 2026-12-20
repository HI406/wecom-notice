package httpapi

import (
	"sync"
	"time"
)

// pushBucket 是单个限流键的令牌桶状态。
type pushBucket struct {
	tokens float64
	last   time.Time
}

// pushLimiter 是按多个维度（sendkey、IP 等）同时限流的令牌桶集合。
type pushLimiter struct {
	mu        sync.Mutex
	perSecond float64
	burst     float64
	buckets   map[string]*pushBucket
	lastSweep time.Time
}

// newPushLimiter 创建推送限流器；perMin<=0 表示关闭限流（返回 nil 亦可被 allow 安全调用）。
//
// 参数：perMin 为每分钟允许请求数；burst 为突发容量（<=0 时取 perMin，至少 1）。
// 返回值：限流器实例。
func newPushLimiter(perMin, burst int64) *pushLimiter {
	if perMin <= 0 {
		return &pushLimiter{perSecond: 0, buckets: make(map[string]*pushBucket)}
	}
	if burst <= 0 {
		burst = perMin
	}
	if burst < 1 {
		burst = 1
	}
	return &pushLimiter{
		perSecond: float64(perMin) / 60.0,
		burst:     float64(burst),
		buckets:   make(map[string]*pushBucket),
		lastSweep: time.Now(),
	}
}

// enabled 判断限流器是否生效。
//
// 参数：无。
// 返回值：perSecond>0 时返回 true。
func (l *pushLimiter) enabled() bool {
	return l != nil && l.perSecond > 0
}

// allow 检查所有维度键是否都还有令牌：全部满足时各扣减 1 并返回 true；任一不满足时返回 false。
//
// 参数：keys 为本次请求涉及的限流键（如令牌哈希维度、IP 维度）；now 为当前时间。
// 返回值：允许返回 true；超限返回 false。
func (l *pushLimiter) allow(keys []string, now time.Time) bool {
	if !l.enabled() {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(keys) == 0 {
		return true
	}
	// 周期性清理长时间空闲的桶，避免 map 无限增长。
	if now.Sub(l.lastSweep) > 10*time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 30*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	// 先计算所有键的可用令牌（不扣减），任一不足则整体拒绝。
	for _, key := range keys {
		b := l.buckets[key]
		if b == nil {
			continue
		}
		elapsed := now.Sub(b.last).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		tokens := b.tokens + elapsed*l.perSecond
		if tokens > l.burst {
			tokens = l.burst
		}
		if tokens < 1 {
			return false
		}
	}
	// 全部满足后统一扣减。
	for _, key := range keys {
		b := l.buckets[key]
		if b == nil {
			l.buckets[key] = &pushBucket{tokens: l.burst - 1, last: now}
			continue
		}
		elapsed := now.Sub(b.last).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		tokens := b.tokens + elapsed*l.perSecond
		if tokens > l.burst {
			tokens = l.burst
		}
		b.tokens = tokens - 1
		b.last = now
	}
	return true
}

// allowPush 使用服务配置的限流器检查推送请求。
//
// 参数：keys 为限流键列表。
// 返回值：允许返回 true。
func (s *Server) allowPush(keys ...string) bool {
	if s.pushLimiter == nil {
		return true
	}
	return s.pushLimiter.allow(keys, time.Now())
}
