package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// totpPeriodSeconds 是 TOTP 时间步长度（RFC 6238 默认 30 秒）。
const totpPeriodSeconds int64 = 30

// totpSecretBytes 是生成 TOTP 密钥的随机字节数（160 bit，Base32 后 32 字符）。
const totpSecretBytes = 20

// GenerateTOTPSecret 生成一个随机 Base32（无填充）TOTP 密钥。
//
// 参数：无。
// 返回值：Base32 密钥字符串与随机源错误。
func GenerateTOTPSecret() (string, error) {
	buf := make([]byte, totpSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 TOTP 密钥随机数失败: %w", err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf), nil
}

// DecodeTOTPSecret 将 Base32 密钥解码为原始字节（忽略大小写、空格与填充）。
//
// 参数：secret 为 Base32 字符串。
// 返回值：解码后的字节与错误。
func DecodeTOTPSecret(secret string) ([]byte, error) {
	normalized := strings.ToUpper(strings.TrimSpace(secret))
	normalized = strings.ReplaceAll(normalized, " ", "")
	normalized = strings.TrimRight(normalized, "=")
	if normalized == "" {
		return nil, fmt.Errorf("TOTP 密钥为空")
	}
	data, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(normalized)
	if err != nil {
		return nil, fmt.Errorf("TOTP 密钥格式不正确: %w", err)
	}
	return data, nil
}

// totpStepAt 计算指定时间对应的 TOTP 时间步。
//
// 参数：t 为时间。
// 返回值：Unix 时间戳除以 30 秒得到的时间步。
func totpStepAt(t time.Time) int64 {
	return t.Unix() / totpPeriodSeconds
}

// GenerateTOTPCode 按 RFC 6238（HMAC-SHA1、6 位数字）计算指定时间步的动态验证码。
//
// 参数：key 为密钥原始字节；step 为时间步。
// 返回值：6 位十进制验证码字符串。
func GenerateTOTPCode(key []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	binaryCode := (uint32(sum[offset])&0x7f)<<24 |
		uint32(sum[offset+1])<<16 |
		uint32(sum[offset+2])<<8 |
		uint32(sum[offset+3])
	code := binaryCode % 1000000
	return fmt.Sprintf("%06d", code)
}

// ValidateTOTP 校验动态验证码（允许前后 skewSteps 个时间步的时钟偏差），返回匹配到的时间步用于防重放。
//
// 参数：secret 为 Base32 密钥；code 为用户输入的 6 位验证码；now 为当前时间；skewSteps 为允许偏差步数（建议 1）。
// 返回值：匹配成功返回时间步与 true；格式错误或验证码不匹配返回 0 与 false。
func ValidateTOTP(secret, code string, now time.Time, skewSteps int) (int64, bool) {
	cleaned := strings.TrimSpace(code)
	if len(cleaned) != 6 {
		return 0, false
	}
	for _, r := range cleaned {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	key, err := DecodeTOTPSecret(secret)
	if err != nil {
		return 0, false
	}
	if skewSteps < 0 {
		skewSteps = 0
	}
	if skewSteps > 2 {
		skewSteps = 2
	}
	base := totpStepAt(now)
	for delta := int64(-skewSteps); delta <= int64(skewSteps); delta++ {
		step := base + delta
		if step < 0 {
			continue
		}
		expected := GenerateTOTPCode(key, step)
		if hmac.Equal([]byte(expected), []byte(cleaned)) {
			return step, true
		}
	}
	return 0, false
}

// BuildOTPAuthURL 生成身份验证器可识别的 otpauth:// 配置链接。
//
// 参数：issuer 为签发方名称；account 为账号名；secret 为 Base32 密钥。
// 返回值：otpauth URL 字符串。
func BuildOTPAuthURL(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	params := url.Values{}
	params.Set("secret", strings.ToUpper(strings.TrimSpace(secret)))
	params.Set("issuer", issuer)
	params.Set("algorithm", "SHA1")
	params.Set("digits", "6")
	params.Set("period", "30")
	return "otpauth://totp/" + label + "?" + params.Encode()
}

// recoveryAlphabet 是恢复码字符集（去掉易混淆的 0/O/1/I/L）。
const recoveryAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

// GenerateRecoveryCodes 生成指定数量的一次性恢复码（格式 XXXX-XXXX）。
//
// 参数：count 为生成数量（<=0 时默认 10）。
// 返回值：明文恢复码列表与随机源错误。
func GenerateRecoveryCodes(count int) ([]string, error) {
	if count <= 0 {
		count = 10
	}
	codes := make([]string, 0, count)
	buf := make([]byte, 8)
	for i := 0; i < count; i++ {
		if _, err := rand.Read(buf); err != nil {
			return nil, fmt.Errorf("生成恢复码随机数失败: %w", err)
		}
		var b strings.Builder
		for j, v := range buf {
			if j == 4 {
				b.WriteByte('-')
			}
			b.WriteByte(recoveryAlphabet[int(v)%len(recoveryAlphabet)])
		}
		codes = append(codes, b.String())
	}
	return codes, nil
}

// NormalizeRecoveryCode 规范化恢复码：去掉空白与连字符并转为大写。
//
// 参数：code 为用户输入的恢复码。
// 返回值：规范化后的恢复码。
func NormalizeRecoveryCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(code)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// HashRecoveryCode 计算恢复码的 SHA-256 十六进制哈希（数据库只保存哈希）。
//
// 参数：code 为明文恢复码。
// 返回值：十六进制哈希字符串。
func HashRecoveryCode(code string) string {
	sum := sha256.Sum256([]byte(NormalizeRecoveryCode(code)))
	return hex.EncodeToString(sum[:])
}

// HashRecoveryCodes 批量计算恢复码哈希。
//
// 参数：codes 为明文恢复码列表。
// 返回值：哈希列表。
func HashRecoveryCodes(codes []string) []string {
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		out = append(out, HashRecoveryCode(c))
	}
	return out
}
