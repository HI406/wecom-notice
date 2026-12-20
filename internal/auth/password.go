// Package auth 提供密码哈希、校验与登录限流等认证基础能力。
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/crypto/argon2"
)

// argon2 参数：64MB 内存、3 次迭代、2 并行度，符合旧规格中的安全基线。
const (
	argonTime    uint32 = 3
	argonMemory  uint32 = 64 * 1024
	argonThreads uint8  = 2
	argonKeyLen  uint32 = 32
	argonSaltLen        = 16
)

// HashPassword 使用 argon2id 对明文密码进行哈希。
//
// 参数：password 为明文密码。
// 返回值：格式为 $argon2id$v=19$m=...,t=...,p=...$salt$hash 的字符串；随机源失败时返回 error。
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成密码盐失败: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		b64.EncodeToString(salt), b64.EncodeToString(hash)), nil
}

// VerifyPassword 以常量时间比较的方式校验明文密码与存储的哈希是否匹配。
//
// 参数：password 为待校验明文；encoded 为 HashPassword 生成的字符串。
// 返回值：匹配返回 true，否则返回 false。
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var memory, timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &timeCost, &threads); err != nil {
		return false
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, timeCost, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ValidatePassword 校验新密码是否满足最低强度要求。
//
// 参数：password 为待设置的明文密码。
// 返回值：不合规时返回中文提示 error；合规返回 nil。
func ValidatePassword(password string) error {
	if len([]rune(password)) < 10 {
		return errors.New("密码至少需要 10 个字符")
	}
	if len(password) > 128 {
		return errors.New("密码不能超过 128 个字符")
	}
	var hasLetter, hasDigit, hasSymbol bool
	for _, r := range password {
		switch {
		case unicode.IsLetter(r):
			hasLetter = true
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			hasSymbol = true
		}
	}
	categories := 0
	for _, ok := range []bool{hasLetter, hasDigit, hasSymbol} {
		if ok {
			categories++
		}
	}
	if categories < 2 {
		return errors.New("密码需要至少包含字母、数字、符号中的两类")
	}
	lower := strings.ToLower(password)
	weak := []string{"1234567890", "password12", "qwertyuiop", "admin12345", "abc1234567"}
	for _, w := range weak {
		if lower == w {
			return errors.New("这个密码太常见了，请换一个更难猜的")
		}
	}
	return nil
}

// ValidateUsername 校验用户名格式（3-32 位字母、数字、下划线、点、短横线）。
//
// 参数：username 为待校验用户名。
// 返回值：不合规时返回中文提示 error；合规返回 nil。
func ValidateUsername(username string) error {
	if len(username) < 3 || len(username) > 32 {
		return errors.New("用户名长度需要在 3 到 32 个字符之间")
	}
	for _, r := range username {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return errors.New("用户名只能包含字母、数字、下划线、点和短横线")
	}
	return nil
}

// ParseInt64 将字符串转为 int64，供路由参数解析等场景使用。
//
// 参数：s 为输入字符串。
// 返回值：解析结果与错误。
func ParseInt64(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}
