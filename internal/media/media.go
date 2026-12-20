// Package media 负责图片媒体的校验、落盘与安全读取（路径完全由服务端生成）。
package media

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// defaultMaxImageBytes 是企业微信图片临时素材的默认上限（2MB）。
const defaultMaxImageBytes int64 = 2 << 20

// Service 封装媒体文件的目录管理、图片校验与读写。
type Service struct {
	rootDir         string
	maxImageBytes   int64
	maxFileBytes    int64
	maxStorageBytes int64
	usageMu         sync.Mutex
	usageAt         time.Time
	usageFiles      int
	usageBytes      int64
	usageValid      bool
}

// New 创建媒体服务并尽力创建 inbound/outbound 目录（失败时记录日志，操作时会再次尝试）。
//
// 参数：dataDir 为数据目录（媒体保存在 dataDir/media）；maxImageBytes 为单张图片字节上限（<=0 时使用默认 2MB）。
// 返回值：媒体服务实例。
func New(dataDir string, maxImageBytes int64) *Service {
	if maxImageBytes <= 0 {
		maxImageBytes = defaultMaxImageBytes
	}
	s := &Service{
		rootDir:       filepath.Join(dataDir, "media"),
		maxImageBytes: maxImageBytes,
		maxFileBytes:  10 << 20,
	}
	if err := s.EnsureDirs(); err != nil {
		slog.Warn("初始化媒体目录失败", "error", err, "root", s.rootDir)
	}
	return s
}

// MaxImageBytes 返回允许的单张图片最大字节数。
//
// 参数：无。
// 返回值：字节上限。
func (s *Service) MaxImageBytes() int64 {
	return s.maxImageBytes
}

// RootDir 返回媒体根目录（dataDir/media）。
//
// 参数：无。
// 返回值：绝对路径。
func (s *Service) RootDir() string {
	return s.rootDir
}

// EnsureDirs 创建媒体根目录及 inbound/outbound 子目录（权限 0700）。
//
// 参数：无。
// 返回值：创建失败返回 error。
func (s *Service) EnsureDirs() error {
	for _, dir := range []string{s.rootDir, filepath.Join(s.rootDir, "inbound"), filepath.Join(s.rootDir, "outbound")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// WriteCheck 通过写入并删除临时文件验证媒体目录可写（供一键诊断使用）。
//
// 参数：无。
// 返回值：不可写时返回 error。
func (s *Service) WriteCheck() error {
	if err := s.EnsureDirs(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.rootDir, ".diag-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	return os.Remove(name)
}

// ValidateImage 校验图片字节大小与真实类型（魔数检测，只允许 JPEG / PNG）。
//
// 参数：data 为文件字节。
// 返回值：MIME 类型、扩展名（含点）；校验失败返回中文错误。
func (s *Service) ValidateImage(data []byte) (string, string, error) {
	if len(data) == 0 {
		return "", "", errors.New("图片内容为空")
	}
	if int64(len(data)) > s.maxImageBytes {
		return "", "", fmt.Errorf("图片大小超过上限（%.1fMB）", float64(s.maxImageBytes)/(1<<20))
	}
	mimeType := http.DetectContentType(data)
	switch mimeType {
	case "image/jpeg":
		return mimeType, ".jpg", nil
	case "image/png":
		return mimeType, ".png", nil
	default:
		return "", "", errors.New("只支持 JPEG 或 PNG 图片")
	}
}

// Save 将图片保存到媒体目录（按 UTC 年月分目录，文件名为 SHA-256，权限 0600）。
//
// 参数：subdir 为 "inbound" 或 "outbound"；data 为图片字节。
// 返回值：相对媒体目录的路径（例如 inbound/2026/12/<sha>.jpg）、SHA-256、MIME 与错误。
func (s *Service) Save(subdir string, data []byte) (string, string, string, error) {
	if subdir != "inbound" && subdir != "outbound" {
		return "", "", "", errors.New("非法的媒体子目录")
	}
	mimeType, ext, err := s.ValidateImage(data)
	if err != nil {
		return "", "", "", err
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	relPath := filepath.ToSlash(filepath.Join(subdir, now.Format("2006"), now.Format("01"), hash+ext))
	fullPath := filepath.Join(s.rootDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o700); err != nil {
		return "", "", "", fmt.Errorf("创建媒体目录失败: %w", err)
	}
	if _, statErr := os.Stat(fullPath); statErr == nil {
		return relPath, hash, mimeType, nil
	}
	if err := os.WriteFile(fullPath, data, 0o600); err != nil {
		return "", "", "", fmt.Errorf("写入媒体文件失败: %w", err)
	}
	if err := os.Chmod(fullPath, 0o600); err != nil {
		slog.Warn("设置媒体文件权限失败", "error", err, "path", fullPath)
	}
	return relPath, hash, mimeType, nil
}

// ResolvePath 将数据库中的相对路径安全解析为媒体根目录下的完整路径（禁止越权路径）。
//
// 参数：relPath 为相对媒体根目录的路径。
// 返回值：完整路径；非法路径返回 error。
func (s *Service) ResolvePath(relPath string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(relPath)))
	if cleaned == "" || cleaned == "." || filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", errors.New("非法的媒体路径")
	}
	full := filepath.Join(s.rootDir, cleaned)
	rel, err := filepath.Rel(s.rootDir, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("非法的媒体路径")
	}
	return full, nil
}
