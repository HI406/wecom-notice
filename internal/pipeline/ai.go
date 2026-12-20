package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"wecom-notice/internal/ai"
	"wecom-notice/internal/store"
	"wecom-notice/internal/webhook"
)

// AI 自动回复的提示词与长度限制常量。
const (
	// defaultAISystemPrompt 是规则未填写系统提示词时使用的默认提示词。
	defaultAISystemPrompt = "你是一个简洁、友好的企业微信助理。请用中文回答，回复尽量简短（建议不超过 500 字），不要编造不确定的信息。"
	// aiMaxContextRunes 是发送给模型的上下文总字符预算（约 4000 字符）。
	aiMaxContextRunes = 4000
	// aiMaxCurrentRunes 是当前用户消息最多保留的字符数。
	aiMaxCurrentRunes = 2000
	// aiMaxHistoryMessageRunes 是单条历史消息最多保留的字符数。
	aiMaxHistoryMessageRunes = 1000
	// aiReplyMaxBytes 是企业微信文本消息的字节上限（UTF-8）。
	aiReplyMaxBytes = 2048
)

// aiJob 是一条待异步生成 AI 回复的自动回复任务。
type aiJob struct {
	botID       int64
	inboundID   int64
	messageID   int64 // 预创建的出站占位消息 ID
	ruleID      int64
	ruleName    string
	sender      string
	content     string
	cfg         store.AIRuleConfig
	fallbackTxt string // 已渲染的 fallback_reply（空串表示未配置）

	// 静态回复渲染结果（AI 失败且未配置 fallback_reply 时使用）。
	staticValid       bool
	staticErr         string
	staticMsgType     string
	staticContent     string
	staticStored      string
	staticTitle       string
	staticDescription string
	staticURL         string
	staticBtnTxt      string
	staticExtra       map[string]any
}

// handleAIReply 为命中规则创建 AI 占位消息并入队异步生成（队列满时立即降级备用回复）。
//
// 参数：bot 为机器人；job 为入站任务；inboundID 为入站消息 ID；rule 为命中规则；aiCfg 为规则 AI 配置；
// vars 为模板变量；各 reply* 为静态回复渲染结果；suppress 是否抑制 webhook 转发；now 为当前时间。
// 返回值：webhook 事件中的 auto_reply 摘要与是否抑制转发。
func (p *Pipeline) handleAIReply(bot *store.Bot, job IncomingJob, inboundID int64, rule *store.KeywordRule, aiCfg *store.AIRuleConfig,
	vars map[string]string, replyContent, replyTitle, replyDescription, replyURL, replyBtnTxt string, suppress bool, now time.Time) (*webhook.AutoReplyInfo, bool) {
	// 预先渲染备用回复与静态回复，供 AI 失败、超时、限流或队列满时使用。
	fallbackRendered := ""
	if strings.TrimSpace(aiCfg.FallbackReply) != "" {
		fallbackRendered = strings.TrimSpace(RenderTemplate(aiCfg.FallbackReply, vars))
	}
	staticValid := true
	staticErr := ""
	staticMsgType, staticContent, staticStored := "", "", ""
	staticExtra := map[string]any{}
	if verifyErr := validateRenderedReply(rule.ReplyType, replyContent, replyTitle, replyDescription, replyURL, replyBtnTxt); verifyErr != nil {
		staticValid = false
		staticErr = verifyErr.Error()
	} else {
		finalType, finalContent, captchaExtracted := PrepareOutgoing(bot, rule.ReplyType, replyContent)
		staticMsgType, staticContent = finalType, finalContent
		staticStored = finalContent
		if rule.ReplyType == "textcard" {
			staticStored = replyTitle
			staticExtra["title"] = replyTitle
			staticExtra["description"] = replyDescription
			staticExtra["url"] = replyURL
			staticExtra["btntxt"] = replyBtnTxt
		}
		if captchaExtracted {
			staticExtra["captcha_extracted"] = true
		}
	}

	extraMap := map[string]any{"rule_id": rule.ID, "rule_name": rule.Name, "ai": true}
	placeholder := &store.Message{
		BotID: bot.ID, Direction: "out", MsgType: "text", Sender: job.From,
		Content: "", Source: "keyword", SourceLabel: "自动回复规则「" + rule.Name + "」（AI 生成）", Status: "generating", ReplyTo: inboundID,
		Extra: ParseExtra(extraMap),
	}
	replyID, insertErr := p.store.InsertMessage(placeholder)
	if insertErr != nil {
		slog.Error("创建 AI 回复占位消息失败", "error", insertErr, "bot_id", bot.ID, "rule_id", rule.ID)
		return nil, suppress
	}

	record := aiJob{
		botID: bot.ID, inboundID: inboundID, messageID: replyID, ruleID: rule.ID, ruleName: rule.Name,
		sender: job.From, content: job.Content, cfg: *aiCfg, fallbackTxt: fallbackRendered,
		staticValid: staticValid, staticErr: staticErr, staticMsgType: staticMsgType,
		staticContent: staticContent, staticStored: staticStored,
		staticTitle: replyTitle, staticDescription: replyDescription, staticURL: replyURL, staticBtnTxt: replyBtnTxt,
		staticExtra: staticExtra,
	}
	p.recordSenderReply(bot.ID, job.From, now)
	p.recordRuleHitAsync(rule.ID)
	select {
	case p.aiQueue <- record:
		return &webhook.AutoReplyInfo{RuleID: rule.ID, RuleName: rule.Name, MessageID: replyID, OK: true}, suppress
	default:
		p.finalizeAIFallback(record, "AI 请求队列已满")
		return &webhook.AutoReplyInfo{RuleID: rule.ID, RuleName: rule.Name, MessageID: replyID, OK: false}, suppress
	}
}

// aiWorker 循环消费 AI 生成队列（并发数由 ai.Client 的全局信号量限制为 2）。
//
// 参数：无。
// 返回值：无。
func (p *Pipeline) aiWorker() {
	defer p.aiWG.Done()
	for job := range p.aiQueue {
		p.processAIJob(job)
	}
}

// processAIJob 处理单条 AI 生成任务：查缓存、组装上下文、调用模型，失败时降级备用回复。
//
// 参数：job 为 AI 任务。
// 返回值：无。
func (p *Pipeline) processAIJob(job aiJob) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("AI 自动回复生成发生 panic", "panic", r, "message_id", job.messageID)
			p.finalizeAIFallback(job, "AI 生成发生内部错误")
		}
	}()
	if p.aiClient == nil {
		p.finalizeAIFallback(job, ai.ErrNotConfigured.Error())
		return
	}
	cacheKey := fmt.Sprintf("%d|%s", job.ruleID, job.content)
	if cached, ok := p.aiClient.GetCachedReply(cacheKey); ok {
		if strings.TrimSpace(cached) != "" {
			p.finalizeAISuccess(job, cached, map[string]any{"ai_cached": true})
			return
		}
	}
	msgs := p.buildAIMessages(job)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	reply, _, err := p.aiClient.Chat(ctx, msgs, ai.ChatOptions{})
	if err != nil {
		slog.Warn("AI 自动回复生成失败，尝试备用回复", "error", err, "bot_id", job.botID, "rule_id", job.ruleID, "message_id", job.messageID)
		p.finalizeAIFallback(job, err.Error())
		return
	}
	reply = strings.TrimSpace(reply)
	if reply == "" {
		p.finalizeAIFallback(job, "AI 服务返回空内容")
		return
	}
	truncated := ai.TruncateUTF8Bytes(reply, aiReplyMaxBytes)
	if strings.TrimSpace(truncated) == "" {
		p.finalizeAIFallback(job, "AI 返回内容为空")
		return
	}
	p.aiClient.PutCachedReply(cacheKey, truncated)
	p.finalizeAISuccess(job, truncated, nil)
}

// buildAIMessages 组装发送给模型的对话：系统提示词（含参考知识）、近期同发送者对话与当前消息。
//
// 参数：job 为 AI 任务。
// 返回值：OpenAI 兼容消息列表（总上下文约 4000 字符以内）。
func (p *Pipeline) buildAIMessages(job aiJob) []ai.Message {
	system := strings.TrimSpace(job.cfg.SystemPrompt)
	if system == "" {
		system = defaultAISystemPrompt
	}
	if knowledge := strings.TrimSpace(job.cfg.KnowledgeText); knowledge != "" {
		system += "\n\n参考资料（仅在与问题相关时使用，不要编造资料之外的信息）：\n" + knowledge
	}
	msgs := make([]ai.Message, 0, job.cfg.ContextMessages+2)
	msgs = append(msgs, ai.Message{Role: "system", Content: system})

	current := strings.TrimSpace(job.content)
	if current == "" {
		current = "[图片]"
	}
	if utf8.RuneCountInString(current) > aiMaxCurrentRunes {
		current = truncateRunes(current, aiMaxCurrentRunes)
	}
	remaining := aiMaxContextRunes - utf8.RuneCountInString(current)
	if remaining < 0 {
		remaining = 0
	}
	if job.cfg.ContextMessages > 0 && remaining > 0 {
		history, err := p.store.ListAIContextMessages(job.botID, job.sender, job.inboundID, job.cfg.ContextMessages)
		if err != nil {
			slog.Warn("读取 AI 上下文消息失败，仅使用当前消息", "error", err, "bot_id", job.botID, "rule_id", job.ruleID)
		} else {
			collected := make([]ai.Message, 0, len(history))
			for _, item := range history {
				content := strings.TrimSpace(item.Content)
				if content == "" {
					continue
				}
				if utf8.RuneCountInString(content) > aiMaxHistoryMessageRunes {
					content = truncateRunes(content, aiMaxHistoryMessageRunes)
				}
				length := utf8.RuneCountInString(content)
				if length > remaining {
					if remaining < 20 {
						break
					}
					content = truncateRunes(content, remaining)
					length = utf8.RuneCountInString(content)
				}
				role := "user"
				if item.Direction == "out" {
					role = "assistant"
				}
				collected = append(collected, ai.Message{Role: role, Content: content})
				remaining -= length
				if remaining <= 0 {
					break
				}
			}
			// history 按 ID 倒序返回，这里反转为时间正序。
			for i := len(collected) - 1; i >= 0; i-- {
				msgs = append(msgs, collected[i])
			}
		}
	}
	msgs = append(msgs, ai.Message{Role: "user", Content: current})
	return msgs
}

// finalizeAISuccess 将 AI 生成的回复写入占位消息并入队发送（最终发送状态由出站 worker 回写）。
//
// 参数：job 为 AI 任务；reply 为模型回复；extraFlags 为附加到消息 extra 的标记（如 ai_cached）。
// 返回值：无。
func (p *Pipeline) finalizeAISuccess(job aiJob, reply string, extraFlags map[string]any) {
	bot, err := p.store.GetBotByID(job.botID)
	if err != nil {
		slog.Warn("读取机器人失败，AI 回复按纯文本发送", "error", err, "bot_id", job.botID)
		bot = nil
	}
	finalType, finalContent, captchaExtracted := PrepareOutgoing(bot, "text", reply)
	if len([]byte(finalContent)) > aiReplyMaxBytes {
		finalContent = ai.TruncateUTF8Bytes(finalContent, aiReplyMaxBytes)
	}
	if strings.TrimSpace(finalContent) == "" {
		p.finalizeAIFallback(job, "AI 回复整理后为空")
		return
	}
	extraMap := map[string]any{"rule_id": job.ruleID, "rule_name": job.ruleName, "ai": true}
	if captchaExtracted {
		extraMap["captcha_extracted"] = true
	}
	for k, v := range extraFlags {
		extraMap[k] = v
	}
	if err := p.store.UpdateMessageOutbound(job.messageID, finalType, finalContent, ParseExtra(extraMap), "sending", ""); err != nil {
		slog.Error("回写 AI 回复内容失败", "error", err, "message_id", job.messageID)
	}
	queued := p.enqueueOutbound(outboundJob{
		botID: job.botID, messageID: job.messageID, to: job.sender,
		msgType: finalType, content: finalContent, ruleID: job.ruleID,
	})
	if !queued {
		_ = p.store.UpdateMessageOutbound(job.messageID, finalType, finalContent, ParseExtra(extraMap), "failed", "自动回复队列已满，请稍后重试")
		p.updateRuleReplyResultAsync(job.ruleID, "failed", "自动回复队列已满，请稍后重试")
		slog.Warn("出站队列已满，AI 回复标记失败", "bot_id", job.botID, "message_id", job.messageID)
		return
	}
	slog.Info("AI 自动回复已生成并入队发送", "bot_id", job.botID, "rule_id", job.ruleID, "message_id", job.messageID)
}

// cloneExtra 复制扩展字段映射（避免并发复用同一 map）。
//
// 参数：src 为源映射；base 为额外合并的基础字段。
// 返回值：新的扩展字段映射。
func cloneExtra(src, base map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range src {
		if k == "rule_id" || k == "rule_name" || k == "ai" {
			continue
		}
		out[k] = v
	}
	return out
}

// finalizeAIFallback 在 AI 失败、超时、限额或队列满时降级：优先使用 fallback_reply，其次使用静态回复；都不可用时标记失败并记录原因。
//
// 参数：job 为 AI 任务；reason 为安全失败原因（不会发送到微信）。
// 返回值：是否成功入队发送备用回复。
func (p *Pipeline) finalizeAIFallback(job aiJob, reason string) bool {
	base := map[string]any{
		"rule_id": job.ruleID, "rule_name": job.ruleName, "ai": true,
		"ai_fallback": true, "ai_error": reason,
	}
	if strings.TrimSpace(job.fallbackTxt) != "" {
		content := ai.TruncateUTF8Bytes(strings.TrimSpace(job.fallbackTxt), aiReplyMaxBytes)
		bot, err := p.store.GetBotByID(job.botID)
		if err != nil {
			bot = nil
		}
		finalType, finalContent, captchaExtracted := PrepareOutgoing(bot, "text", content)
		if len([]byte(finalContent)) > aiReplyMaxBytes {
			finalContent = ai.TruncateUTF8Bytes(finalContent, aiReplyMaxBytes)
		}
		if strings.TrimSpace(finalContent) == "" {
			return p.finalizeAIFallbackStatic(job, base, reason)
		}
		extra := cloneExtra(nil, base)
		if captchaExtracted {
			extra["captcha_extracted"] = true
		}
		if err := p.store.UpdateMessageOutbound(job.messageID, finalType, finalContent, ParseExtra(extra), "sending", ""); err != nil {
			slog.Error("回写 AI 备用回复失败", "error", err, "message_id", job.messageID)
		}
		queued := p.enqueueOutbound(outboundJob{
			botID: job.botID, messageID: job.messageID, to: job.sender,
			msgType: finalType, content: finalContent, ruleID: job.ruleID,
		})
		if !queued {
			_ = p.store.UpdateMessageOutbound(job.messageID, finalType, finalContent, ParseExtra(extra), "failed", "自动回复队列已满，请稍后重试")
			p.updateRuleReplyResultAsync(job.ruleID, "failed", "自动回复队列已满，请稍后重试")
			return false
		}
		slog.Info("AI 回复失败，已使用规则备用回复", "bot_id", job.botID, "rule_id", job.ruleID, "message_id", job.messageID, "reason", reason)
		return true
	}
	return p.finalizeAIFallbackStatic(job, base, reason)
}

// finalizeAIFallbackStatic 使用规则的静态回复内容作为最后降级方案；静态回复也不可用时标记失败。
//
// 参数：job 为 AI 任务；base 为已包含 AI 失败标记的扩展字段；reason 为安全失败原因。
// 返回值：是否成功入队发送。
func (p *Pipeline) finalizeAIFallbackStatic(job aiJob, base map[string]any, reason string) bool {
	if !job.staticValid {
		errText := "AI 生成失败：" + reason
		if job.staticErr != "" {
			errText += "；静态回复也不可用：" + job.staticErr
		}
		extra := cloneExtra(nil, base)
		_ = p.store.UpdateMessageOutbound(job.messageID, "text", "", ParseExtra(extra), "failed", errText)
		p.updateRuleReplyResultAsync(job.ruleID, "failed", errText)
		slog.Warn("AI 自动回复失败且无可用备用回复", "bot_id", job.botID, "rule_id", job.ruleID, "message_id", job.messageID, "reason", reason)
		return false
	}
	extra := cloneExtra(job.staticExtra, base)
	if err := p.store.UpdateMessageOutbound(job.messageID, job.staticMsgType, job.staticStored, ParseExtra(extra), "sending", ""); err != nil {
		slog.Error("回写 AI 静态备用回复失败", "error", err, "message_id", job.messageID)
	}
	queued := p.enqueueOutbound(outboundJob{
		botID: job.botID, messageID: job.messageID, to: job.sender,
		msgType: job.staticMsgType, content: job.staticContent,
		title: job.staticTitle, description: job.staticDescription, url: job.staticURL, btnTxt: job.staticBtnTxt,
		ruleID: job.ruleID,
	})
	if !queued {
		_ = p.store.UpdateMessageOutbound(job.messageID, job.staticMsgType, job.staticStored, ParseExtra(extra), "failed", "自动回复队列已满，请稍后重试")
		p.updateRuleReplyResultAsync(job.ruleID, "failed", "自动回复队列已满，请稍后重试")
		slog.Warn("出站队列已满，AI 静态备用回复标记失败", "bot_id", job.botID, "message_id", job.messageID)
		return false
	}
	slog.Info("AI 回复失败，已使用静态回复兜底", "bot_id", job.botID, "rule_id", job.ruleID, "message_id", job.messageID, "reason", reason)
	return true
}

// truncateRunes 按字符数截断字符串。
//
// 参数：s 为输入字符串；n 为最多保留的字符数。
// 返回值：截断后的字符串。
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	out := []rune(s)
	return string(out[:n])
}
