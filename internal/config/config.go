// Package config 负责读取并校验服务运行所需的环境变量配置。
package config

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config 保存服务运行期间不会变化的配置项。
type Config struct {
	ListenAddr        string // HTTP 监听地址，例如 :8080
	DataDir           string // 数据目录（SQLite 数据库、自动生成的密钥文件）
	DBPath            string // SQLite 数据库文件路径
	SetupCode         string // 首次初始化管理员时使用的一次性交接码
	SetupCodeGenerate bool   // true 表示交接码由程序随机生成，需要打印到日志
	AppSecretKey      string // 用于加密凭据的原始密钥文本（内部会再做 SHA-256）
	DevMode           bool   // 仅本地开发/测试使用：跳过 ESA 验证码前端要求并暴露模拟器
	WecomAPIBase      string // 企业微信 API 基础地址，测试时可指向 httptest 模拟服务
	Version           string // 程序版本号，显示在页面与日志中
	PublicBaseURL     string // 站点对外访问根地址（例如 https://wecom.example.com），设置后优先用于生成回调地址与判定 HTTPS
	//
	// 阿里云 ESA AI 验证码（身份标与场景 ID 属于公开配置，非密钥）
	CaptchaPrefix  string // ESA 身份标 prefix
	CaptchaSceneID string // ESA 验证场景 ID
	CaptchaRegion  string // ESA 验证码地域：cn 或 sgp

	MediaMaxImageBytes int64 // 单张图片最大字节数（环境变量 MEDIA_MAX_IMAGE_BYTES，默认 2MB）

	MediaMaxFileBytes  int64 // 入站语音/视频/文件单文件最大字节数（MEDIA_MAX_FILE_BYTES，默认 10MB，范围 64KB–20MB）
	MediaRetentionDays int   // 媒体保留天数（MEDIA_RETENTION_DAYS，默认 0 表示永久保留）
	MediaStorageMaxMB  int64 // 媒体目录总容量上限 MB（MEDIA_STORAGE_MAX_MB，默认 0 表示不限制）

	PushRateLimitPerMin  int64 // 推送接口每 sendkey/IP 每分钟令牌数（PUSH_RATE_LIMIT_PER_MIN，默认 120，0 关闭）
	PushRateBurst        int64 // 推送接口令牌桶突发容量（PUSH_RATE_BURST，默认 30）
	MessageRetentionDays int   // 消息保留天数（MESSAGE_RETENTION_DAYS，默认 0 永久保留）
	AuditRetentionDays   int   // 审计日志保留天数（AUDIT_RETENTION_DAYS，默认 0 永久保留）
}

// buildVersion 是随源码维护并编译进二进制的语义化版本号（大版本=架构调整，中版本=功能升级，小版本=细节调整）。
// 修改版本号后需要同步打 git tag（例如 v3.6.0），GitHub Actions 会据此发布同版本 Docker 镜像并更新 latest。
var buildVersion = "3.6.0"

// defaultSetupCodeCharset 是自动生成部署交接码时使用的字符集（去掉了 0/O/1/I 等易混字符）。
const defaultSetupCodeCharset = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// Load 从环境变量加载配置。
//
// 参数：无。
// 返回值：解析完成的 *Config；若目录/密钥文件无法创建则返回 error。
func Load() (*Config, error) {
	cfg := &Config{
		ListenAddr:    envOr("LISTEN_ADDR", ":8080"),
		DataDir:       envOr("DATA_DIR", "./data"),
		SetupCode:     strings.TrimSpace(os.Getenv("SETUP_CODE")),
		AppSecretKey:  strings.TrimSpace(os.Getenv("APP_SECRET_KEY")),
		DevMode:       envBool("DEV_MODE"),
		WecomAPIBase:  strings.TrimRight(envOr("WECOM_API_BASE", "https://qyapi.weixin.qq.com"), "/"),
		Version:       buildVersion,
		PublicBaseURL: strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/"),

		CaptchaPrefix:  envOr("ESA_CAPTCHA_PREFIX", ""),
		CaptchaSceneID: envOr("ESA_CAPTCHA_SCENE_ID", ""),
		CaptchaRegion:  envOr("ESA_CAPTCHA_REGION", "cn"),

		MediaMaxImageBytes: envInt64("MEDIA_MAX_IMAGE_BYTES", 2<<20),

		MediaMaxFileBytes:  envInt64("MEDIA_MAX_FILE_BYTES", 10<<20),
		MediaRetentionDays: int(envInt64AllowZero("MEDIA_RETENTION_DAYS", 0)),
		MediaStorageMaxMB:  envInt64AllowZero("MEDIA_STORAGE_MAX_MB", 0),

		PushRateLimitPerMin:  envInt64AllowZero("PUSH_RATE_LIMIT_PER_MIN", 120),
		PushRateBurst:        envInt64AllowZero("PUSH_RATE_BURST", 30),
		MessageRetentionDays: int(envInt64AllowZero("MESSAGE_RETENTION_DAYS", 0)),
		AuditRetentionDays:   int(envInt64AllowZero("AUDIT_RETENTION_DAYS", 0)),
	}
	if cfg.PushRateLimitPerMin > 100000 {
		cfg.PushRateLimitPerMin = 100000
	}
	if cfg.PushRateBurst <= 0 {
		cfg.PushRateBurst = 30
	}
	if cfg.PushRateBurst > 1000 {
		cfg.PushRateBurst = 1000
	}
	if cfg.MessageRetentionDays < 0 {
		cfg.MessageRetentionDays = 0
	}
	if cfg.AuditRetentionDays < 0 {
		cfg.AuditRetentionDays = 0
	}
	if cfg.MediaMaxFileBytes < 64<<10 {
		cfg.MediaMaxFileBytes = 64 << 10
	}
	if cfg.MediaMaxFileBytes > 20<<20 {
		cfg.MediaMaxFileBytes = 20 << 20
	}
	if cfg.MediaRetentionDays < 0 {
		cfg.MediaRetentionDays = 0
	}
	if cfg.MediaStorageMaxMB < 0 {
		cfg.MediaStorageMaxMB = 0
	}
	if cfg.MediaMaxImageBytes < 64<<10 {
		cfg.MediaMaxImageBytes = 64 << 10
	}
	if cfg.MediaMaxImageBytes > 10<<20 {
		cfg.MediaMaxImageBytes = 10 << 20
	}

	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	absDataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	cfg.DataDir = absDataDir
	cfg.DBPath = filepath.Join(cfg.DataDir, "wecom.db")

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}

	if cfg.SetupCode == "" {
		code, err := randomCode(12)
		if err != nil {
			return nil, err
		}
		cfg.SetupCode = code
		cfg.SetupCodeGenerate = true
	}

	if cfg.AppSecretKey == "" {
		key, err := loadOrCreateSecretKeyFile(filepath.Join(cfg.DataDir, "secret.key"))
		if err != nil {
			return nil, err
		}
		cfg.AppSecretKey = key
	}

	// 校验企业微信 API 地址格式，避免测试配置写错导致启动后所有请求都失败。
	if _, err := url.ParseRequestURI(cfg.WecomAPIBase); err != nil {
		return nil, err
	}
	return cfg, nil
}

// envOr 读取环境变量，若为空则返回默认值。
//
// 参数：key 为环境变量名；def 为默认值。
// 返回值：最终使用的字符串。
func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// envInt64 读取整型环境变量，未设置或解析失败时返回默认值。
//
// 参数：key 为环境变量名；def 为默认值。
// 返回值：解析成功且大于 0 时返回该值，否则返回默认值。
func envInt64(key string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return def
	}
	return v
}

// envInt64AllowZero 读取允许为 0 的整型环境变量，未设置或解析失败时返回默认值。
//
// 参数：key 为环境变量名；def 为默认值。
// 返回值：解析成功且大于等于 0 时返回该值，否则返回默认值。
func envInt64AllowZero(key string, def int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return def
	}
	return v
}

// envBool 将环境变量解析为布尔值，仅 "1"/"true"/"yes"/"on" 视为真。
//
// 参数：key 为环境变量名。
// 返回值：解析后的布尔值。
func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// randomCode 生成指定长度的随机交接码。
//
// 参数：n 为长度。
// 返回值：随机字符串；若系统随机源出错则返回 error。
func randomCode(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i := range buf {
		out[i] = defaultSetupCodeCharset[int(buf[i])%len(defaultSetupCodeCharset)]
	}
	return string(out), nil
}

// loadOrCreateSecretKeyFile 读取或创建自动生成的应用密钥文件（权限 0600）。
//
// 参数：path 为密钥文件路径。
// 返回值：密钥文本；读写失败时返回 error。
func loadOrCreateSecretKeyFile(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			return s, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	key := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(key+"\n"), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", err
	}
	return key, nil
}

// WebhookRetryDelays 返回出站 webhook 失败后的重试等待时间；测试中会通过配置覆盖为更短时间。
//
// 参数：无。
// 返回值：每次重试前的等待时长切片（不含首次尝试）。
func WebhookRetryDelays() []time.Duration {
	return []time.Duration{1 * time.Second, 5 * time.Second, 25 * time.Second}
}
