package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"wecom-notice/internal/wecom"
)

// humanBytes 将字节数格式化为易读字符串（B/KB/MB/GB）。
//
// 参数：n 为字节数。
// 返回值：格式化后的字符串。
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// handleSessionsList 返回当前所有未过期的登录会话（标记当前会话），供管理员踢出其他设备。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSessionsList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	list, err := s.store.ListActiveSessions()
	if err != nil {
		slog.Error("查询登录会话失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "查询登录会话失败")
		return
	}
	currentPrefix := ""
	if c, cerr := r.Cookie(cookieName); cerr == nil && c.Value != "" {
		h := sha256Hex(c.Value)
		if len(h) >= 12 {
			currentPrefix = h[:12]
		}
	}
	for i := range list {
		if currentPrefix != "" && list[i].ID == currentPrefix {
			list[i].Current = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

// handleSessionDelete 按会话 ID（token 哈希前 12 位）踢下线一个会话（禁止踢出当前会话）。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	user, _, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	prefix := strings.ToLower(strings.TrimSpace(r.PathValue("prefix")))
	if !isHexString(prefix) || len(prefix) != 12 {
		writeErr(w, http.StatusBadRequest, "会话编号不合法")
		return
	}
	if c, cerr := r.Cookie(cookieName); cerr == nil && c.Value != "" {
		h := sha256Hex(c.Value)
		if len(h) >= 12 && strings.EqualFold(h[:12], prefix) {
			writeErr(w, http.StatusBadRequest, "不能踢出当前正在使用的登录会话，请直接退出登录")
			return
		}
	}
	removed, err := s.store.DeleteSessionByPrefix(prefix)
	if err != nil {
		slog.Error("删除登录会话失败", "error", err)
		writeErr(w, http.StatusInternalServerError, "踢下线失败")
		return
	}
	if removed == 0 {
		writeErr(w, http.StatusNotFound, "会话不存在或已过期")
		return
	}
	s.audit(user.Username, "session_kicked", "踢下线了一个登录会话（"+prefix+"）", clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
}

// isHexString 判断字符串是否只包含十六进制字符。
//
// 参数：s 为待判断字符串。
// 返回值：非空且全部为 0-9a-f 时返回 true。
func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for _, ch := range s {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}

// handleDiagnostics 一键运行运行环境与配置检查，返回逐项结果与汇总。
//
// 参数：w 为响应写入器；r 为请求。
// 返回值：无。
func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	type checkItem struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Status  string `json:"status"` // ok / warn / error
		Message string `json:"message"`
	}
	checks := make([]checkItem, 0, 12)
	add := func(id, title, status, message string) {
		checks = append(checks, checkItem{ID: id, Title: title, Status: status, Message: message})
	}

	// 1) 数据库与迁移版本。
	if err := s.store.Ping(); err != nil {
		add("database", "数据库连接", "error", "SQLite 连接失败："+err.Error())
	} else if ver, verr := s.store.SchemaVersion(); verr != nil {
		add("database", "数据库连接", "warn", "数据库可连接，但读取结构版本失败："+verr.Error())
	} else {
		add("database", "数据库连接", "ok", fmt.Sprintf("SQLite 连接正常，数据结构版本 v%d", ver))
	}
	// 2) 媒体目录可写。
	if s.media == nil {
		add("media_dir", "媒体目录", "warn", "媒体服务未初始化，图片收发将不可用")
	} else if err := s.media.WriteCheck(); err != nil {
		add("media_dir", "媒体目录", "error", "媒体目录不可写："+err.Error())
	} else {
		add("media_dir", "媒体目录", "ok", "媒体目录可写，图片收发功能可用")
	}
	// 2.0) 媒体存储占用与容量上限。
	if s.media != nil {
		if files, bytesUsed, uerr := s.media.Usage(); uerr != nil {
			add("media_storage", "媒体存储占用", "warn", "统计媒体目录使用量失败："+uerr.Error())
		} else {
			msg := fmt.Sprintf("%d 个文件，占用 %s", files, humanBytes(bytesUsed))
			status := "ok"
			if s.cfg.MediaStorageMaxMB > 0 {
				limitBytes := s.cfg.MediaStorageMaxMB << 20
				msg += " / 上限 " + humanBytes(limitBytes)
				if limitBytes > 0 && bytesUsed*100/limitBytes >= 90 {
					status = "warn"
					msg += "（已使用 90% 以上，请清理或调大 MEDIA_STORAGE_MAX_MB）"
				}
			}
			if s.cfg.MediaMaxFileBytes > 0 {
				msg += "；单文件上限 " + humanBytes(s.cfg.MediaMaxFileBytes)
			}
			if count, totalBytes, oldest, newest, serr := s.store.MediaStorageSummary(); serr == nil {
				msg += fmt.Sprintf("；数据库记录 %d 条（逻辑 %s）", count, humanBytes(totalBytes))
				if oldest != "" {
					msg += "，最早 " + oldest
				}
				if newest != "" {
					msg += "，最新 " + newest
				}
			}
			add("media_storage", "媒体存储占用", status, msg)
		}
	}
	// 2.1) 后台 ESA AI 人机验证开关状态。
	if !s.captchaEnabled() {
		add("captcha_toggle", "ESA AI 人机验证开关", "warn", "管理员已在系统设置中关闭人机验证，登录页暂不要求人机验证（仅建议测试期间使用），正式上线前请到「系统设置」重新开启")
	}
	// 2.2) 定时发送调度器与保留期清理状态。
	s.schedMu.Lock()
	schedRunning := s.schedulerRunning
	s.schedMu.Unlock()
	if enabled, failed, nextRun, serr := s.store.SchedulerSummary(); serr == nil {
		msg := fmt.Sprintf("调度器%s；启用计划 %d 个，累计失败 %d 次", map[bool]string{true: "运行中", false: "未运行"}[schedRunning], enabled, failed)
		if nextRun != "" {
			msg += "，下一次执行 " + nextRun
		}
		status := "ok"
		if !schedRunning {
			status = "warn"
			msg += "（仅通过主程序启动服务时才会运行调度器）"
		} else if failed > 0 {
			status = "warn"
		}
		add("scheduler", "定时发送调度器", status, msg)
	} else {
		add("scheduler", "定时发送调度器", "warn", "读取调度状态失败："+serr.Error())
	}
	// 2.3) 消息处理队列与丢弃计数。
	if s.pipeline != nil {
		qs := s.pipeline.QueueStats()
		status := "ok"
		msg := fmt.Sprintf("入站队列 %d/%d，出站队列 %d/%d", qs.InboundQueued, qs.InboundCapacity, qs.OutboundQueued, qs.OutboundCapacity)
		if qs.InboundDropped > 0 || qs.OutboundDropped > 0 {
			status = "warn"
			msg += fmt.Sprintf("；累计丢弃 入站 %d / 出站 %d，请检查服务器负载或调大队列容量", qs.InboundDropped, qs.OutboundDropped)
		}
		add("pipeline_queue", "消息处理队列", status, msg)
	}
	// 2.4) 即将过期的 API Token 提醒（7 天内）。
	if expiring, terr := s.store.CountExpiringTokens(time.Now(), time.Now().Add(7*24*time.Hour)); terr == nil && expiring > 0 {
		add("token_expiry", "API Token 有效期", "warn", fmt.Sprintf("有 %d 个读取 Token 将在 7 天内过期，请到「接入后端」查看并重新生成", expiring))
	}
	// 3) 应用加密密钥。
	if len(s.cfg.AppSecretKey) < 16 {
		add("app_secret", "应用加密密钥", "error", "APP_SECRET_KEY 长度不足，凭据加密强度不够")
	} else {
		add("app_secret", "应用加密密钥", "ok", "APP_SECRET_KEY 已配置")
	}
	// 4) 默认机器人及逐项状态。
	bot, berr := s.store.GetDefaultBot()
	if berr != nil {
		add("bot", "默认机器人", "error", "尚未初始化默认机器人")
	} else {
		if !bot.Enabled {
			add("bot", "默认机器人", "error", "默认机器人「"+bot.Name+"」已被停用")
		} else if bot.CorpID == "" || bot.CorpSecretEnc == "" || bot.AgentID == 0 {
			add("bot", "默认机器人", "error", "默认机器人「"+bot.Name+"」凭据不完整，请在配置向导填写企业 ID、AgentId 和 Secret")
		} else {
			add("bot", "默认机器人", "ok", "默认机器人「"+bot.Name+"」配置完整（路由 /"+bot.RouteSuffix+"）")
		}
		if bot.TokenVerifiedAt != "" {
			add("token_verified", "企业微信凭据验证", "ok", "已验证通过（"+bot.TokenVerifiedAt+"）")
		} else {
			add("token_verified", "企业微信凭据验证", "warn", "尚未验证凭据，请在配置向导第 3 步点击验证")
		}
		// 实时调用企业微信 gettoken 验证凭据是否仍然有效（5 秒超时，不记录 Secret）。
		if bot.CorpID != "" && bot.AgentID != 0 && bot.CorpSecretEnc != "" && s.wecom != nil {
			if secret, derr := s.box.Decrypt(bot.CorpSecretEnc); derr == nil && secret != "" {
				s.wecom.InvalidateToken(bot.ID)
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				_, gerr := s.wecom.GetToken(ctx, bot.ID, bot.CorpID, secret)
				cancel()
				if gerr != nil {
					add("gettoken", "企业微信实时 gettoken", "warn", "实时校验凭据失败："+wecom.HumanizeError(gerr))
				} else {
					add("gettoken", "企业微信实时 gettoken", "ok", "实时调用 gettoken 成功，企业微信凭据有效")
				}
			}
		}
		if bot.CallbackToken == "" || bot.CallbackAESKeyEnc == "" {
			add("callback", "回调凭据", "warn", "尚未生成回调 Token 与 EncodingAESKey，微信回复与关键词自动回复不可用")
		} else if bot.CallbackVerifiedAt == "" {
			add("callback", "回调凭据", "warn", "回调凭据已生成，但企业微信尚未验证通过（可在向导第 5 步验证）")
		} else {
			add("callback", "回调凭据", "ok", "回调凭据已生成并通过企业微信验证（"+bot.CallbackVerifiedAt+"）")
		}
		if bot.SendKeyHash != "" {
			add("sendkey", "推送口令 sendkey", "ok", "主 sendkey 已生成（"+bot.SendKeyHint+"）")
		} else {
			add("sendkey", "推送口令 sendkey", "warn", "尚未生成 sendkey，脚本推送与后端发送 API 不可用")
		}
		if wh, werr := s.store.GetWebhookByBot(bot.ID); werr != nil || wh.URL == "" || wh.SecretEnc == "" {
			add("webhook", "出站 webhook 转发", "warn", "未配置出站转发（如果只用拉取 API 可以忽略）")
		} else if !wh.Enabled {
			add("webhook", "出站 webhook 转发", "warn", "出站转发已配置但未启用")
		} else {
			add("webhook", "出站 webhook 转发", "ok", "出站转发已启用："+wh.URL)
		}
		// 5) 今日转发失败数。
		nowLocal := time.Now()
		startLocal := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, nowLocal.Location()).UTC().Format(time.RFC3339)
		failedToday := 0
		if deliveries, derr := s.store.ListDeliveriesForBot(100, bot.ID); derr == nil {
			for _, d := range deliveries {
				if d.Status == "failed" && d.CreatedAt >= startLocal {
					failedToday++
				}
			}
		}
		if failedToday > 0 {
			add("deliveries", "出站转发投递", "warn", fmt.Sprintf("今日有 %d 条转发失败，可在「接入后端」页面查看并重试", failedToday))
		} else {
			add("deliveries", "出站转发投递", "ok", "今日没有失败的转发投递")
		}
	}
	// 6) 登录验证码。
	prefix, sceneID, _ := s.effectiveCaptcha()
	if prefix != "" && sceneID != "" {
		add("captcha", "登录验证码（ESA）", "ok", "已配置 ESA 验证码，前缀 "+prefix)
	} else {
		add("captcha", "登录验证码（ESA）", "warn", "未配置 ESA 验证码，生产环境登录建议开启")
	}
	// 7) 对外地址与 HTTPS。
	publicBase := strings.TrimRight(strings.TrimSpace(s.cfg.PublicBaseURL), "/")
	if publicBase == "" {
		add("public_url", "对外访问地址", "warn", "未配置 PUBLIC_BASE_URL，回调地址与转发中的图片链接可能不准确")
	} else if strings.HasPrefix(publicBase, "https://") {
		add("public_url", "对外访问地址", "ok", "PUBLIC_BASE_URL="+publicBase)
	} else {
		add("public_url", "对外访问地址", "warn", "PUBLIC_BASE_URL 不是 https 地址："+publicBase)
	}
	summary := map[string]int{"ok": 0, "warn": 0, "error": 0}
	for _, c := range checks {
		summary[c.Status]++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"checked_at": time.Now().UTC().Format(time.RFC3339),
		"summary":    summary,
		"checks":     checks,
	})
}
