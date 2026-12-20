package auth

import (
	"testing"
	"time"
)

// TestPasswordHashAndVerify 验证 argon2id 哈希与校验。
func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("MyStrongPass!2026")
	if err != nil {
		t.Fatal(err)
	}
	if hash == "MyStrongPass!2026" {
		t.Fatal("不能返回明文")
	}
	if !VerifyPassword("MyStrongPass!2026", hash) {
		t.Fatal("正确密码应通过校验")
	}
	if VerifyPassword("WrongPass!2026", hash) {
		t.Fatal("错误密码不应通过")
	}
}

// TestValidatePasswordAndUsername 验证密码与用户名校验规则。
func TestValidatePasswordAndUsername(t *testing.T) {
	if err := ValidatePassword("short"); err == nil {
		t.Fatal("过短密码应拒绝")
	}
	if err := ValidatePassword("onlyletterslong"); err == nil {
		t.Fatal("只有字母应拒绝")
	}
	if err := ValidatePassword("GoodPass!2026"); err != nil {
		t.Fatalf("合规密码不应报错: %v", err)
	}
	if err := ValidateUsername("ab"); err == nil {
		t.Fatal("过短用户名应拒绝")
	}
	if err := ValidateUsername("bad user"); err == nil {
		t.Fatal("含空格用户名应拒绝")
	}
	if err := ValidateUsername("alice_01"); err != nil {
		t.Fatalf("合规用户名不应报错: %v", err)
	}
}

// TestLimiterLockAndReset 验证失败计数、锁定与重置逻辑。
func TestLimiterLockAndReset(t *testing.T) {
	l := NewLimiter(5, 15*time.Minute, 15*time.Minute)
	now := time.Unix(100, 0)
	l.SetNow(func() time.Time { return now })
	key := "login:1.2.3.4|alice"
	for i := 0; i < 5; i++ {
		if ok, _ := l.Allow(key); !ok {
			t.Fatalf("第 %d 次应允许尝试", i+1)
		}
		l.Fail(key)
	}
	if ok, wait := l.Allow(key); ok || wait <= 0 {
		t.Fatalf("第 6 次应被锁定，ok=%v wait=%d", ok, wait)
	}
	now = now.Add(15*time.Minute + time.Second)
	if ok, _ := l.Allow(key); !ok {
		t.Fatal("锁定到期后应恢复尝试")
	}
	l.Fail(key)
	l.Reset(key)
	if ok, _ := l.Allow(key); !ok {
		t.Fatal("Reset 后应允许")
	}
}
