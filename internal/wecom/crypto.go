// Package wecom 封装企业微信的加解密、回调验签与 API 调用。
package wecom

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// ComputeSignature 计算企业微信回调签名：SHA1(sort(token, timestamp, nonce, encrypt) 拼接)。
//
// 参数：token 为回调 Token；timestamp 为时间戳；nonce 为随机串；encrypt 为密文。
// 返回值：小写十六进制签名字符串。
func ComputeSignature(token, timestamp, nonce, encrypt string) string {
	parts := []string{token, timestamp, nonce, encrypt}
	sort.Strings(parts)
	h := sha1.Sum([]byte(strings.Join(parts, "")))
	return hex.EncodeToString(h[:])
}

// VerifySignature 以常量时间比较的方式校验企业微信回调签名。
//
// 参数：token、timestamp、nonce、encrypt 为签名要素；signature 为企业微信传入的签名。
// 返回值：匹配返回 true。
func VerifySignature(token, timestamp, nonce, encrypt, signature string) bool {
	if len(signature) != 40 {
		return false
	}
	expected := ComputeSignature(token, timestamp, nonce, encrypt)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(strings.ToLower(signature))) == 1
}

// decodeAESKey 将 43 位 EncodingAESKey 解码为 32 字节密钥。
//
// 参数：aesKeyStr 为企业微信后台的 EncodingAESKey。
// 返回值：32 字节密钥；格式错误时返回 error。
func decodeAESKey(aesKeyStr string) ([]byte, error) {
	aesKeyStr = strings.TrimSpace(aesKeyStr)
	if len(aesKeyStr) != 43 {
		return nil, errors.New("EncodingAESKey 长度必须为 43 个字符")
	}
	raw, err := base64.StdEncoding.DecodeString(aesKeyStr + "=")
	if err != nil {
		return nil, fmt.Errorf("EncodingAESKey base64 解码失败: %w", err)
	}
	if len(raw) != 32 {
		return nil, errors.New("EncodingAESKey 解码后长度不是 32 字节")
	}
	return raw, nil
}

// pkcs7Unpad 去除 PKCS7 填充并校验填充合法性。
//
// 参数：data 为解密后的数据块。
// 返回值：去填充后的数据；填充非法时返回 error。
func pkcs7Unpad(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("解密数据为空")
	}
	pad := int(data[len(data)-1])
	if pad < 1 || pad > 32 || pad > len(data) {
		return nil, errors.New("PKCS7 填充不合法")
	}
	for _, b := range data[len(data)-pad:] {
		if int(b) != pad {
			return nil, errors.New("PKCS7 填充内容不合法")
		}
	}
	return data[:len(data)-pad], nil
}

// pkcs7Pad 对明文追加 PKCS7 填充。
//
// 参数：data 为明文；blockSize 为块大小（固定 32，用于兼容企业微信 32 字节块填充）。
// 返回值：填充后的数据。
func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - len(data)%blockSize
	if pad == 0 {
		pad = blockSize
	}
	return append(data, bytes.Repeat([]byte{byte(pad)}, pad)...)
}

// DecryptAES 解密企业微信回调密文。
//
// 参数：aesKeyStr 为 EncodingAESKey；encrypted 为 base64 密文。
// 返回值：消息明文、receiveId（用于与 corpid 校验）以及错误。
func DecryptAES(aesKeyStr, encrypted string) (string, string, error) {
	key, err := decodeAESKey(aesKeyStr)
	if err != nil {
		return "", "", err
	}
	cipherText, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil {
		return "", "", fmt.Errorf("密文 base64 解码失败: %w", err)
	}
	if len(cipherText) == 0 || len(cipherText)%aes.BlockSize != 0 {
		return "", "", errors.New("密文长度不是 AES 块大小的整数倍")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", fmt.Errorf("创建 AES 解密器失败: %w", err)
	}
	iv := key[:aes.BlockSize]
	plain := make([]byte, len(cipherText))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, cipherText)
	plain, err = pkcs7Unpad(plain)
	if err != nil {
		return "", "", err
	}
	if len(plain) < 20 {
		return "", "", errors.New("解密后数据长度不足")
	}
	msgLen := binary.BigEndian.Uint32(plain[16:20])
	if int(msgLen) > len(plain)-20 {
		return "", "", errors.New("解密后消息长度字段不合法")
	}
	msg := string(plain[20 : 20+int(msgLen)])
	receiveID := string(plain[20+int(msgLen):])
	return msg, receiveID, nil
}

// EncryptAES 按企业微信格式加密明文（用于本地测试与开发模式回调模拟器）。
//
// 参数：aesKeyStr 为 EncodingAESKey；msg 为消息明文；receiveID 为企业 ID。
// 返回值：base64 密文；参数非法或随机源失败时返回 error。
func EncryptAES(aesKeyStr, msg, receiveID string) (string, error) {
	key, err := decodeAESKey(aesKeyStr)
	if err != nil {
		return "", err
	}
	randomPrefix := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, randomPrefix); err != nil {
		return "", fmt.Errorf("生成随机前缀失败: %w", err)
	}
	msgBytes := []byte(msg)
	body := make([]byte, 0, 16+4+len(msgBytes)+len(receiveID))
	body = append(body, randomPrefix...)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(msgBytes)))
	body = append(body, lenBuf[:]...)
	body = append(body, msgBytes...)
	body = append(body, []byte(receiveID)...)
	padded := pkcs7Pad(body, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("创建 AES 加密器失败: %w", err)
	}
	iv := key[:aes.BlockSize]
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return base64.StdEncoding.EncodeToString(out), nil
}

// EncryptedEnvelope 是企业微信回调 POST body 中的外层 XML 结构。
type EncryptedEnvelope struct {
	Encrypt string `xml:"Encrypt"`
}

// BuildEnvelopeXML 构造包含密文的外层 XML（用于开发模式模拟回调）。
//
// 参数：encrypt 为 base64 密文。
// 返回值：XML 字符串。
func BuildEnvelopeXML(encrypt string) string {
	return fmt.Sprintf("<xml><ToUserName><![CDATA[dev]]></ToUserName><Encrypt><![CDATA[%s]]></Encrypt></xml>", encrypt)
}
