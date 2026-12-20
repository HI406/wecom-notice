package pipeline

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"wecom-notice/internal/store"
	"wecom-notice/internal/textfmt"
)

// shanghaiZone 固定东八区时区（避免 scratch 镜像缺少时区数据库导致 LoadLocation 失败）。
var shanghaiZone = time.FixedZone("Asia/Shanghai", 8*3600)

// templateVarPattern 匹配回复模板中的 {{变量名}}（变量名允许字母、数字与下划线）。
var templateVarPattern = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_]+)\s*\}\}`)

// BuildReplyVars 构建自动回复模板变量映射。
//
// 参数：rule 为命中规则；match 为匹配结果；sender 为发送者标识；botName/botRoute 为机器人名称与路由后缀；
// content 为入站文本（图片消息为空时按 [图片] 处理）；now 为当前时间。
// 返回值：变量名到字符串值的映射（包含 content/sender/bot/bot_route/rule/date/time/match0～match9）。
func BuildReplyVars(rule *store.KeywordRule, match *store.KeywordMatch, sender, botName, botRoute, content string, now time.Time) map[string]string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		trimmed = "[图片]"
	}
	local := now.In(shanghaiZone)
	vars := map[string]string{
		"content":   trimmed,
		"sender":    sender,
		"bot":       botName,
		"bot_route": botRoute,
		"rule":      "",
		"date":      local.Format("2006-01-02"),
		"time":      local.Format("15:04:05"),
		"match0":    "",
	}
	if rule != nil {
		vars["rule"] = rule.Name
	}
	if match != nil {
		vars["match0"] = match.Match0
	}
	for i := 0; i < 9; i++ {
		key := "match" + strconv.Itoa(i+1)
		if match != nil && i < len(match.Captures) {
			vars[key] = match.Captures[i]
		} else {
			vars[key] = ""
		}
	}
	return vars
}

// RenderTemplate 将模板中的 {{变量}} 替换为对应值，未识别的变量原样保留。
//
// 参数：tpl 为模板字符串；vars 为变量映射。
// 返回值：渲染后的字符串。
func RenderTemplate(tpl string, vars map[string]string) string {
	if !strings.Contains(tpl, "{{") {
		return tpl
	}
	return templateVarPattern.ReplaceAllStringFunc(tpl, func(token string) string {
		sub := templateVarPattern.FindStringSubmatch(token)
		if len(sub) != 2 {
			return token
		}
		if v, ok := vars[sub[1]]; ok {
			return v
		}
		return token
	})
}

// validateRenderedReply 校验模板渲染后的回复是否满足企业微信长度与格式约束。
//
// 参数：replyType 为回复类型；content/title/description/url/btnTxt 为渲染后的各字段。
// 返回值：校验失败返回中文错误（调用方应标记失败且不发送）。
func validateRenderedReply(replyType, content, title, description, url, btnTxt string) error {
	switch strings.ToLower(strings.TrimSpace(replyType)) {
	case "text":
		if strings.TrimSpace(content) == "" {
			return errors.New("回复内容渲染后为空")
		}
		if len([]byte(content)) > 2048 {
			return errors.New("回复内容渲染后超过企业微信文本长度限制（2048 字节）")
		}
	case "markdown":
		if strings.TrimSpace(content) == "" {
			return errors.New("回复内容渲染后为空")
		}
		if len([]byte(content)) > 4096 {
			return errors.New("回复内容渲染后超过企业微信 Markdown 长度限制（4096 字节）")
		}
	case "textcard":
		if strings.TrimSpace(title) == "" || strings.TrimSpace(url) == "" {
			return errors.New("链接卡片渲染后缺少标题或跳转链接")
		}
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return errors.New("链接卡片跳转链接必须以 http:// 或 https:// 开头")
		}
		if utf8.RuneCountInString(title) > 128 || utf8.RuneCountInString(description) > 512 || len(url) > 2048 {
			return errors.New("链接卡片渲染后内容超过企业微信长度限制")
		}
	default:
		return fmt.Errorf("不支持的回复类型: %s", replyType)
	}
	return nil
}

// PrepareOutgoing 按机器人开关统一预处理发往微信的文本类消息：命中验证码时提取验证码并按纯文本重排。
//
// 参数：bot 为机器人配置（可为 nil）；msgType 为消息类型；content 为文本内容。
// 返回值：最终消息类型、最终内容、是否提取到验证码。
// 说明：仅处理 text / markdown；命中验证码时强制改为 text（微信端不支持 Markdown）；图片/链接卡片不改写。
func PrepareOutgoing(bot *store.Bot, msgType, content string) (string, string, bool) {
	t := strings.ToLower(strings.TrimSpace(msgType))
	if t == "" {
		t = "text"
	}
	if t != "text" && t != "markdown" {
		return t, content, false
	}
	if bot == nil || !bot.CaptchaExtractEnabled {
		return t, content, false
	}
	formatted, _, found := textfmt.FormatCaptchaMessage(content)
	if !found {
		return t, content, false
	}
	return "text", formatted, true
}

// parseHHMM 将 HH:MM 解析为一天中的分钟数。
//
// 参数：raw 为时间字符串（如 23:00）。
// 返回值：分钟数与是否合法。
func parseHHMM(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	parsed, err := time.Parse("15:04", raw)
	if err != nil {
		return 0, false
	}
	return parsed.Hour()*60 + parsed.Minute(), true
}

// inQuietHours 判断当前时间是否处于静默时段（支持跨午夜，如 23:00～07:00；开始等于结束视为不启用）。
//
// 参数：start/end 为静默开始/结束时间（HH:MM）；now 为当前时间。
// 返回值：处于静默时段返回 true。
func inQuietHours(start, end string, now time.Time) bool {
	start = strings.TrimSpace(start)
	end = strings.TrimSpace(end)
	if start == "" || end == "" || start == end {
		return false
	}
	startMin, ok1 := parseHHMM(start)
	endMin, ok2 := parseHHMM(end)
	if !ok1 || !ok2 {
		return false
	}
	local := now.In(shanghaiZone)
	current := local.Hour()*60 + local.Minute()
	if startMin < endMin {
		return current >= startMin && current < endMin
	}
	return current >= startMin || current < endMin
}

// overSenderLimit 判断发送者在最近一小时内是否已达到自动回复上限（同时清理过期计数）。
//
// 参数：botID 为机器人 ID；sender 为发送者；maxPerHour 为每小时上限（0 表示不限制）；now 为当前时间。
// 返回值：达到上限返回 true。
func (p *Pipeline) overSenderLimit(botID int64, sender string, maxPerHour int, now time.Time) bool {
	if maxPerHour <= 0 {
		return false
	}
	key := fmt.Sprintf("%d|%s", botID, sender)
	cutoff := now.Add(-time.Hour)
	p.senderMu.Lock()
	defer p.senderMu.Unlock()
	list := p.senderReplies[key]
	kept := make([]time.Time, 0, len(list))
	for _, t := range list {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(p.senderReplies, key)
	} else {
		p.senderReplies[key] = kept
	}
	return len(kept) >= maxPerHour
}

// recordSenderReply 记录发送者一次自动回复时间（用于单人小时限频计数）。
//
// 参数：botID 为机器人 ID；sender 为发送者；now 为当前时间。
// 返回值：无。
func (p *Pipeline) recordSenderReply(botID int64, sender string, now time.Time) {
	key := fmt.Sprintf("%d|%s", botID, sender)
	cutoff := now.Add(-time.Hour)
	p.senderMu.Lock()
	defer p.senderMu.Unlock()
	// 定期清理一小时前已无有效计数的键，避免 map 无限增长。
	if len(p.senderReplies) > 2048 {
		for k, times := range p.senderReplies {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(p.senderReplies, k)
			}
		}
	}
	p.senderReplies[key] = append(p.senderReplies[key], now)
}
