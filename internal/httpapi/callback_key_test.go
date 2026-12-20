package httpapi

import (
	"encoding/base64"
	"testing"
)

// TestRandomAESKeyLettersDigitsOnly 验证企业微信后台可接受的 EncodingAESKey 格式与解码。
func TestRandomAESKeyLettersDigitsOnly(t *testing.T) {
	for i := 0; i < 64; i++ {
		key, err := randomAESKey()
		if err != nil {
			t.Fatal(err)
		}
		if len(key) != 43 {
			t.Fatalf("AESKey 长度应为 43，实际为 %d", len(key))
		}
		for _, c := range key {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				t.Fatalf("AESKey 含非字母数字字符：%q", c)
			}
		}
		raw, err := base64.StdEncoding.DecodeString(key + "=")
		if err != nil || len(raw) != 32 {
			t.Fatalf("生成的回调密钥无法解码为32字节：len=%d err=%v", len(raw), err)
		}
	}
}
