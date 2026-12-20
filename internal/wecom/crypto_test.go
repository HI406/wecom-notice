package wecom

import (
	"encoding/base64"
	"strings"
	"testing"
)

// TestComputeSignature 使用手工计算的 SHA1 向量验证回调签名算法。
func TestComputeSignature(t *testing.T) {
	got := ComputeSignature("QDG6eK", "1409659813", "1372623149", "msg_encrypt")
	want := "03f517394a827a639ee127c5e42728b3d9c841fb"
	if got != want {
		t.Fatalf("签名不匹配: got %s want %s", got, want)
	}
	if !VerifySignature("QDG6eK", "1409659813", "1372623149", "msg_encrypt", want) {
		t.Fatal("正确签名应校验通过")
	}
	if VerifySignature("QDG6eK", "1409659813", "1372623149", "msg_encrypt", strings.Repeat("0", 40)) {
		t.Fatal("错误签名不应通过")
	}
}

// TestEncryptDecryptRoundTrip 验证 AES 加解密往返与 receiveId 提取。
func TestEncryptDecryptRoundTrip(t *testing.T) {
	aesKey := base64.RawStdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	msg := "<xml><Content><![CDATA[你好，微信]]></Content></xml>"
	enc, err := EncryptAES(aesKey, msg, "ww1234567890")
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	plain, receiveID, err := DecryptAES(aesKey, enc)
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if plain != msg || receiveID != "ww1234567890" {
		t.Fatalf("解密内容不匹配: plain=%q receiveID=%q", plain, receiveID)
	}
	if _, _, err := DecryptAES(strings.Repeat("a", 43), enc); err == nil {
		t.Fatal("使用错误密钥应解密失败")
	}
}

// TestDecodeAESKeyInvalid 验证非法 EncodingAESKey 会被拒绝。
func TestDecodeAESKeyInvalid(t *testing.T) {
	if _, err := decodeAESKey("short"); err == nil {
		t.Fatal("长度不对的 AESKey 应报错")
	}
}
