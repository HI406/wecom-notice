// Package secure 提供敏感凭据的对称加解密能力（AES-256-GCM）。
package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

// encPrefix 用于标识加密后的字符串，便于区分历史明文数据。
const encPrefix = "enc:v1:"

// Box 是持有 AES-GCM 实例的加密盒，可并发安全使用。
type Box struct {
	aead cipher.AEAD
}

// NewBox 使用原始密钥文本派生 32 字节密钥并构造加密盒。
//
// 参数：rawKey 为 APP_SECRET_KEY 或自动生成的密钥文本。
// 返回值：加密盒实例；派生失败时返回 error。
func NewBox(rawKey string) (*Box, error) {
	if strings.TrimSpace(rawKey) == "" {
		return nil, errors.New("加密密钥不能为空")
	}
	sum := sha256.Sum256([]byte(rawKey))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, fmt.Errorf("创建 AES 加密器失败: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("创建 GCM 加密器失败: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Encrypt 加密明文；空字符串原样返回空字符串。
//
// 参数：plain 为待加密明文。
// 返回值：形如 enc:v1:<base64(nonce+ciphertext)> 的密文；随机源错误时返回 error。
func (b *Box) Encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	// 已经是密文时不重复加密，保证重复保存配置的幂等。
	if strings.HasPrefix(plain, encPrefix) {
		return plain, nil
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成加密随机数失败: %w", err)
	}
	sealed := b.aead.Seal(nonce, nonce, []byte(plain), nil)
	return encPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Decrypt 解密由 Encrypt 生成的密文；空字符串原样返回。
//
// 参数：cipherText 为 enc:v1: 开头的密文。
// 返回值：明文；格式错误或认证失败时返回 error。
func (b *Box) Decrypt(cipherText string) (string, error) {
	if cipherText == "" {
		return "", nil
	}
	if !strings.HasPrefix(cipherText, encPrefix) {
		// 兼容历史明文，避免升级时数据无法读取；新写入的数据一律加密。
		return cipherText, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cipherText, encPrefix))
	if err != nil {
		return "", fmt.Errorf("密文 base64 解码失败: %w", err)
	}
	nonceSize := b.aead.NonceSize()
	if len(raw) < nonceSize {
		return "", errors.New("密文长度不合法")
	}
	nonce, sealed := raw[:nonceSize], raw[nonceSize:]
	plain, err := b.aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", fmt.Errorf("密文解密失败: %w", err)
	}
	return string(plain), nil
}
