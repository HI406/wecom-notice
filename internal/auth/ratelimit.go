package auth

import (
	"sync"
	"time"
)

// Limiter 是基于内存的登录/初始化失败限流器。
// 按 key（IP、IP+账号等）统计失败次数，达到阈值后锁定一段时间。
type Limiter struct {
	mu          sync.Mutex
	entries     map[string]*limitEntry
	maxFailures int
	window      time.Duration
	lockFor     time.Duration
	now         func() time.Time
}

// limitEntry 记录单个 key 的失败窗口与锁定截止时间。
type limitEntry struct {
	failures    int
	firstFailAt time.Time
	lastFailAt  time.Time
	lockedUntil time.Time
}

// NewLimiter 创建限流器。
//
// 参数：maxFailures 为窗口内允许的最大失败次数；window 为统计窗口；lockFor 为触发后的锁定时长。
// 返回值：限流器实例。
func NewLimiter(maxFailures int, window, lockFor time.Duration) *Limiter {
	return &Limiter{
		entries:     make(map[string]*limitEntry),
		maxFailures: maxFailures,
		window:      window,
		lockFor:     lockFor,
		now:         time.Now,
	}
}

// SetNow 注入时间函数，便于单元测试控制时间推进。
//
// 参数：now 为返回当前时间的函数。
// 返回值：无。
func (l *Limiter) SetNow(now func() time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.now = now
}

// Allow 判断某个 key 当前是否允许尝试。
//
// 参数：key 为限流键。
// 返回值：允许返回 true；被锁定返回 false 和剩余等待秒数（向上取整）。
func (l *Limiter) Allow(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.cleanupLocked(now)
	e, ok := l.entries[key]
	if !ok {
		return true, 0
	}
	if !e.lockedUntil.IsZero() && now.Before(e.lockedUntil) {
		remain := int(e.lockedUntil.Sub(now).Seconds())
		if remain < 1 {
			remain = 1
		}
		return false, remain
	}
	// 锁定已过期或失败窗口已过期，重置计数。
	if now.Sub(e.firstFailAt) > l.window {
		delete(l.entries, key)
	}
	return true, 0
}

// Fail 记录一次失败；达到阈值时进入锁定。
//
// 参数：key 为限流键。
// 返回值：无。
func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	e, ok := l.entries[key]
	if !ok || now.Sub(e.firstFailAt) > l.window {
		e = &limitEntry{firstFailAt: now}
		l.entries[key] = e
	}
	e.failures++
	e.lastFailAt = now
	if e.failures >= l.maxFailures {
		e.lockedUntil = now.Add(l.lockFor)
	}
}

// Reset 清除某个 key 的失败记录（例如登录成功后）。
//
// 参数：key 为限流键。
// 返回值：无。
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// cleanupLocked 在锁内清理过期的记录，避免内存无限增长。
//
// 参数：now 为当前时间。
// 返回值：无。
func (l *Limiter) cleanupLocked(now time.Time) {
	if len(l.entries) < 256 {
		return
	}
	for k, e := range l.entries {
		if now.Sub(e.lastFailAt) > l.window && (e.lockedUntil.IsZero() || now.After(e.lockedUntil)) {
			delete(l.entries, k)
		}
	}
}
