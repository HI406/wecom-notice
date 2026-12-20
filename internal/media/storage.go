package media

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// maxFileSizeBytes 是入站语音/视频/文件允许的最大字节数上限（20MB）。
const maxFileSizeBytes int64 = 20 << 20

// SetLimits 设置非图片媒体的单文件大小上限与媒体目录总容量上限（0 表示不限制容量）。
//
// 参数：maxFileBytes 为单文件字节上限（<=0 时使用默认 10MB，最大 20MB）；maxStorageBytes 为总容量字节上限。
// 返回值：无。
func (s *Service) SetLimits(maxFileBytes, maxStorageBytes int64) {
	if maxFileBytes <= 0 {
		maxFileBytes = 10 << 20
	}
	if maxFileBytes > maxFileSizeBytes {
		maxFileBytes = maxFileSizeBytes
	}
	if maxFileBytes < 64<<10 {
		maxFileBytes = 64 << 10
	}
	s.maxFileBytes = maxFileBytes
	if maxStorageBytes < 0 {
		maxStorageBytes = 0
	}
	s.maxStorageBytes = maxStorageBytes
}

// MaxFileBytes 返回语音/视频/文件允许的最大字节数。
//
// 参数：无。
// 返回值：字节上限。
func (s *Service) MaxFileBytes() int64 {
	if s.maxFileBytes <= 0 {
		return 10 << 20
	}
	return s.maxFileBytes
}

// MaxStorageBytes 返回媒体目录总容量上限（0 表示不限制）。
//
// 参数：无。
// 返回值：字节上限。
func (s *Service) MaxStorageBytes() int64 {
	return s.maxStorageBytes
}

// Usage 统计媒体目录当前的文件数与总字节数（2 秒短缓存，避免频繁遍历目录）。
//
// 参数：无。
// 返回值：文件数量、总字节数与遍历错误。
func (s *Service) Usage() (int, int64, error) {
	s.usageMu.Lock()
	if s.usageValid && time.Since(s.usageAt) < 2*time.Second {
		files, bytes := s.usageFiles, s.usageBytes
		s.usageMu.Unlock()
		return files, bytes, nil
	}
	s.usageMu.Unlock()
	files, bytes := 0, int64(0)
	err := filepath.WalkDir(s.rootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		files++
		bytes += info.Size()
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, 0, err
	}
	s.usageMu.Lock()
	s.usageAt, s.usageFiles, s.usageBytes, s.usageValid = time.Now(), files, bytes, true
	s.usageMu.Unlock()
	return files, bytes, nil
}

// invalidateUsage 使媒体容量缓存立即失效（写入或删除文件后调用）。
//
// 参数：无。
// 返回值：无。
func (s *Service) invalidateUsage() {
	s.usageMu.Lock()
	s.usageValid = false
	s.usageMu.Unlock()
}

// SaveMedia 保存图片/语音/视频/文件到媒体目录（按 UTC 年月分目录，文件名 SHA-256，权限 0600）。
//
// 参数：subdir 为 "inbound" 或 "outbound"；data 为字节；kind 为 image/voice/video/file；
// formatHint 为企业微信 XML 中的 Format 字段（如 amr/mp4）；originalName 为原始文件名（仅用于展示与扩展名推断）。
// 返回值：相对媒体目录路径、SHA-256、MIME 与错误。
func (s *Service) SaveMedia(subdir string, data []byte, kind, formatHint, originalName string) (string, string, string, error) {
	if subdir != "inbound" && subdir != "outbound" {
		return "", "", "", errors.New("非法的媒体子目录")
	}
	if kind == "" || kind == "image" {
		return s.Save(subdir, data)
	}
	if len(data) == 0 {
		return "", "", "", errors.New("媒体内容为空")
	}
	if int64(len(data)) > s.MaxFileBytes() {
		return "", "", "", fmt.Errorf("文件大小超过上限（%.1fMB）", float64(s.MaxFileBytes())/(1<<20))
	}
	if s.maxStorageBytes > 0 {
		_, used, err := s.Usage()
		if err == nil && used+int64(len(data)) > s.maxStorageBytes {
			return "", "", "", errors.New("媒体存储空间已满，请联系管理员清理或调大容量上限")
		}
	}
	mimeType := resolveMediaMime(kind, data, formatHint, originalName)
	ext := mediaExt(kind, mimeType, formatHint, originalName)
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
	_ = os.Chmod(fullPath, 0o600)
	s.invalidateUsage()
	return relPath, hash, mimeType, nil
}

// RemoveFile 删除媒体目录下的指定相对路径文件（非法路径或文件不存在时静默忽略）。
//
// 参数：relPath 为相对媒体根目录路径。
// 返回值：删除失败返回 error。
func (s *Service) RemoveFile(relPath string) error {
	if strings.TrimSpace(relPath) == "" {
		return nil
	}
	full, err := s.ResolvePath(relPath)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.invalidateUsage()
	return nil
}

// resolveMediaMime 根据类型、内容嗅探、Format 提示与文件名推断媒体 MIME。
//
// 参数：kind 为媒体类型；data 为文件字节；formatHint 为格式提示；originalName 为原始文件名。
// 返回值：规范化后的 MIME 字符串。
func resolveMediaMime(kind string, data []byte, formatHint, originalName string) string {
	detected := http.DetectContentType(data)
	if idx := strings.Index(detected, ";"); idx > 0 {
		detected = strings.TrimSpace(detected[:idx])
	}
	byFormat := strings.ToLower(strings.TrimSpace(formatHint))
	if m, ok := formatMime[byFormat]; ok {
		if detected == "application/octet-stream" || detected == "text/plain" || kind == "voice" || kind == "video" {
			return m
		}
	}
	if detected != "" && detected != "application/octet-stream" {
		return detected
	}
	if ext := safeExt(filepath.Ext(originalName)); ext != "" {
		if t := mime.TypeByExtension(ext); t != "" {
			if idx := strings.Index(t, ";"); idx > 0 {
				t = strings.TrimSpace(t[:idx])
			}
			return t
		}
	}
	if kind == "file" {
		return "application/octet-stream"
	}
	return detected
}

// formatMime 是企业微信 Format 字段到 MIME 的映射。
var formatMime = map[string]string{
	"amr":   "audio/amr",
	"speex": "audio/speex",
	"mp3":   "audio/mpeg",
	"wav":   "audio/wav",
	"ogg":   "audio/ogg",
	"mp4":   "video/mp4",
	"mov":   "video/quicktime",
	"webm":  "video/webm",
}

// mediaExt 选择保存扩展名：优先使用 MIME 对应扩展名，其次 Format/原始文件名，未知用 .bin。
//
// 参数：kind 为媒体类型；mimeType 为 MIME；formatHint 为格式提示；originalName 为原始文件名。
// 返回值：带点的扩展名。
func mediaExt(kind, mimeType, formatHint, originalName string) string {
	if exts, err := mime.ExtensionsByType(mimeType); err == nil && len(exts) > 0 {
		ext := strings.ToLower(exts[0])
		if ext == ".jpeg" {
			ext = ".jpg"
		}
		if safeExt(ext) != "" {
			return ext
		}
	}
	if h := strings.ToLower(strings.TrimSpace(formatHint)); safeExt("."+h) != "" {
		return "." + h
	}
	if ext := strings.ToLower(filepath.Ext(originalName)); safeExt(ext) != "" {
		return ext
	}
	if kind == "voice" {
		return ".amr"
	}
	return ".bin"
}

// safeExt 校验扩展名仅包含字母数字且长度合理，避免写入异常文件名。
//
// 参数：ext 为带点扩展名。
// 返回值：合法时返回小写扩展名，否则返回空串。
func safeExt(ext string) string {
	e := strings.ToLower(strings.TrimSpace(ext))
	if len(e) < 2 || len(e) > 9 || !strings.HasPrefix(e, ".") {
		return ""
	}
	for _, r := range e[1:] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return e
}

// SanitizeFilename 清理原始文件名中的路径与控制字符，仅保留展示用安全名称。
//
// 参数：name 为原始文件名。
// 返回值：清理后的文件名（空串返回 "file"）。
func SanitizeFilename(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 180 {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." {
		return "file"
	}
	return out
}
