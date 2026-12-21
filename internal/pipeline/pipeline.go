// Package pipeline 负责入站消息的异步处理：先存档，再触发关键词自动回复并转发到出站 webhook。
package pipeline

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wecom-notice/internal/ai"
	"wecom-notice/internal/media"
	"wecom-notice/internal/secure"
	"wecom-notice/internal/store"
	"wecom-notice/internal/webhook"
	"wecom-notice/internal/wecom"
)

// IncomingJob 是企业微信回调解析出的一条入站消息任务。
type IncomingJob struct {
	BotID        int64
	BotRoute     string
	From         string
	MsgType      string
	Content      string
	MediaID      string
	Extra        string // 附加的原始摘要 JSON
	ReceivedAt   time.Time
	Format       string // 入站语音/视频的格式提示（如 amr/mp4）
	ThumbMediaID string // 入站视频缩略图素材 ID
	FileName     string // 入站文件原始文件名
	FileSize     int64  // 入站文件字节数（企业微信 XML 声明值，仅作展示）
	SourceLabel  string // 入站来源说明（如“企业微信回调”或“开发模式模拟”）
	SourceIP     string // 回调请求来源 IP（用于审计）
	SourceAgent  string // 回调请求 User-Agent
}

// outboundJob 是一条待异步发送的自动回复任务。
type outboundJob struct {
	botID       int64
	messageID   int64
	to          string
	msgType     string
	content     string
	title       string
	description string
	url         string
	btnTxt      string
	ruleID      int64 // 触发本次回复的规则 ID（0 表示非规则触发），用于回写发送结果
}

// Pipeline 持有有界队列与固定数量的 worker，异步处理入站消息与自动回复发送。
type Pipeline struct {
	store         *store.Store
	box           *secure.Box
	wecom         *wecom.Client
	hook          *webhook.Service
	media         *media.Service
	aiClient      *ai.Client
	publicBaseURL string
	queue         chan IncomingJob
	outQueue      chan outboundJob
	aiQueue       chan aiJob
	stopCh        chan struct{}
	wg            sync.WaitGroup
	outWG         sync.WaitGroup
	aiWG          sync.WaitGroup
	workers       int
	outWorker     int
	aiWorkerCount int

	// 关键词规则进程内缓存、AI 规则配置缓存、冷却与发送者限频状态（单进程部署，修改规则后由管理 API 失效缓存）。
	ruleMu        sync.Mutex
	ruleMap       map[int64][]store.KeywordRule
	aiCfgMap      map[int64]*store.AIRuleConfig
	coolMu        sync.Mutex
	cooldown      map[string]time.Time
	senderMu      sync.Mutex
	senderReplies map[string][]time.Time
	now           func() time.Time

	// 队列容量与丢弃计数（诊断用原子计数，无锁低开销）。
	queueCap        int
	outQueueCap     int
	inboundDropped  atomic.Int64
	outboundDropped atomic.Int64
}

// QueueStats 是流水线队列运行状态快照（供一键诊断展示）。
type QueueStats struct {
	InboundQueued    int   `json:"inbound_queued"`
	InboundCapacity  int   `json:"inbound_capacity"`
	InboundDropped   int64 `json:"inbound_dropped"`
	OutboundQueued   int   `json:"outbound_queued"`
	OutboundCapacity int   `json:"outbound_capacity"`
	OutboundDropped  int64 `json:"outbound_dropped"`
}

// QueueStats 返回当前入站/出站队列长度、容量与累计丢弃计数。
//
// 参数：无。
// 返回值：队列状态快照。
func (p *Pipeline) QueueStats() QueueStats {
	if p == nil {
		return QueueStats{}
	}
	return QueueStats{
		InboundQueued: len(p.queue), InboundCapacity: p.queueCap, InboundDropped: p.inboundDropped.Load(),
		OutboundQueued: len(p.outQueue), OutboundCapacity: p.outQueueCap, OutboundDropped: p.outboundDropped.Load(),
	}
}

// New 创建消息处理流水线。
//
// 参数：st 为存储层；box 为凭据加解密盒；wc 为企业微信客户端（用于自动回复与媒体下载）；hook 为出站 webhook 服务；
// ms 为媒体存储服务；aiClient 为 AI 客户端（可为 nil，表示不启用 AI 能力）；publicBaseURL 为站点对外根地址（用于生成图片签名下载链接）；
// workers 为入站 worker 数；queueSize 为入站队列容量。
// 返回值：流水线实例（需调用 Start 启动）。
func New(st *store.Store, box *secure.Box, wc *wecom.Client, hook *webhook.Service, ms *media.Service, aiClient *ai.Client, publicBaseURL string, workers, queueSize int) *Pipeline {
	if workers <= 0 {
		workers = 8
	}
	if queueSize <= 0 {
		queueSize = 1000
	}
	return &Pipeline{
		store:         st,
		box:           box,
		wecom:         wc,
		hook:          hook,
		media:         ms,
		aiClient:      aiClient,
		publicBaseURL: strings.TrimRight(publicBaseURL, "/"),
		queue:         make(chan IncomingJob, queueSize),
		outQueue:      make(chan outboundJob, 200),
		aiQueue:       make(chan aiJob, 8),
		queueCap:      queueSize,
		outQueueCap:   200,
		stopCh:        make(chan struct{}),
		workers:       workers,
		outWorker:     4,
		aiWorkerCount: 2,
		ruleMap:       make(map[int64][]store.KeywordRule),
		aiCfgMap:      make(map[int64]*store.AIRuleConfig),
		cooldown:      make(map[string]time.Time),
		senderReplies: make(map[string][]time.Time),
		now:           time.Now,
	}
}

// Start 启动入站与自动回复发送的 worker 协程。
//
// 参数：无。
// 返回值：无。
func (p *Pipeline) Start() {
	for i := 0; i < p.workers; i++ {
		p.wg.Add(1)
		go p.worker()
	}
	for i := 0; i < p.aiWorkerCount; i++ {
		p.aiWG.Add(1)
		go p.aiWorker()
	}
	for i := 0; i < p.outWorker; i++ {
		p.outWG.Add(1)
		go p.outboundWorker()
	}
}

// Stop 关闭队列并等待 worker 处理完剩余任务。
//
// 参数：无。
// 返回值：无。
func (p *Pipeline) Stop() {
	close(p.stopCh)
	close(p.queue)
	p.wg.Wait()
	// 入站 worker 全部退出后再关闭 AI 与出站队列，避免向已关闭队列发送。
	close(p.aiQueue)
	p.aiWG.Wait()
	close(p.outQueue)
	p.outWG.Wait()
}

// Enqueue 非阻塞地投递一条入站消息任务。
//
// 参数：job 为消息任务。
// 返回值：入队成功返回 true；队列已满返回 false（调用方应记录丢弃日志）。
func (p *Pipeline) Enqueue(job IncomingJob) bool {
	select {
	case p.queue <- job:
		return true
	default:
		p.inboundDropped.Add(1)
		return false
	}
}

// InvalidateKeywordRules 使指定机器人的关键词规则缓存失效（管理端新增/修改/删除规则后调用）。
//
// 参数：botID 为机器人 ID；传 0 表示清空全部机器人的缓存。
// 返回值：无。
func (p *Pipeline) InvalidateKeywordRules(botID int64) {
	p.ruleMu.Lock()
	defer p.ruleMu.Unlock()
	// 规则 AI 配置缓存条目较少，任意规则或 AI 设置变更时整体清空最安全。
	p.aiCfgMap = make(map[int64]*store.AIRuleConfig)
	if botID <= 0 {
		p.ruleMap = make(map[int64][]store.KeywordRule)
		return
	}
	delete(p.ruleMap, botID)
}

// getAIRuleConfig 读取规则的 AI 配置（优先命中进程内缓存）。
//
// 参数：ruleID 为规则 ID。
// 返回值：AI 配置；查询失败返回 nil。
func (p *Pipeline) getAIRuleConfig(ruleID int64) *store.AIRuleConfig {
	p.ruleMu.Lock()
	cached, ok := p.aiCfgMap[ruleID]
	p.ruleMu.Unlock()
	if ok {
		return cached
	}
	cfg, err := p.store.GetAIRuleConfig(ruleID)
	if err != nil {
		slog.Error("读取规则 AI 配置失败", "error", err, "rule_id", ruleID)
		return nil
	}
	p.ruleMu.Lock()
	p.aiCfgMap[ruleID] = cfg
	p.ruleMu.Unlock()
	return cfg
}

// getKeywordRules 读取机器人的关键词规则（优先命中进程内缓存，减少每条入站消息的数据库查询）。
//
// 参数：botID 为机器人 ID。
// 返回值：按优先级排序的规则列表；查询失败返回 nil。
func (p *Pipeline) getKeywordRules(botID int64) []store.KeywordRule {
	p.ruleMu.Lock()
	cached, ok := p.ruleMap[botID]
	p.ruleMu.Unlock()
	if ok {
		return cached
	}
	rules, err := p.store.ListKeywordRules(botID)
	if err != nil {
		slog.Error("读取关键词规则失败", "error", err, "bot_id", botID)
		return nil
	}
	p.ruleMu.Lock()
	p.ruleMap[botID] = rules
	p.ruleMu.Unlock()
	return rules
}

// allowCooldown 检查同机器人+同发送者+同规则的冷却，并记录本次命中时间。
//
// 参数：botID 为机器人 ID；from 为发送者；rule 为命中的规则；now 为当前时间。
// 返回值：允许发送返回 true；仍在冷却期返回 false。
func (p *Pipeline) allowCooldown(botID int64, from string, rule *store.KeywordRule, now time.Time) bool {
	if rule.CooldownSec <= 0 {
		return true
	}
	key := fmt.Sprintf("%d|%s|%d", botID, from, rule.ID)
	p.coolMu.Lock()
	defer p.coolMu.Unlock()
	// 定期清理过期冷却项，避免 map 无限增长。
	if len(p.cooldown) > 1024 {
		for k, t := range p.cooldown {
			if !now.Before(t) {
				delete(p.cooldown, k)
			}
		}
	}
	if until, ok := p.cooldown[key]; ok && now.Before(until) {
		return false
	}
	p.cooldown[key] = now.Add(time.Duration(rule.CooldownSec) * time.Second)
	return true
}

// worker 循环消费入站队列中的任务。
//
// 参数：无。
// 返回值：无。
func (p *Pipeline) worker() {
	defer p.wg.Done()
	for job := range p.queue {
		p.process(job)
	}
}

// outboundWorker 循环消费自动回复发送队列。
//
// 参数：无。
// 返回值：无。
func (p *Pipeline) outboundWorker() {
	defer p.outWG.Done()
	for job := range p.outQueue {
		p.sendAutoReply(job)
	}
}

// sendAutoReply 调用企业微信发送一条关键词自动回复，并把最终状态回写到消息记录。
//
// 参数：job 为待发送的自动回复任务。
// 返回值：无。
func (p *Pipeline) sendAutoReply(job outboundJob) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("发送自动回复发生 panic", "panic", r, "message_id", job.messageID)
			_ = p.store.UpdateMessageStatus(job.messageID, "failed", "发送自动回复时发生内部错误")
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if p.wecom == nil {
		_ = p.store.UpdateMessageStatus(job.messageID, "failed", "发送组件未初始化")
		return
	}
	bot, err := p.store.GetActiveBotByID(job.botID)
	if err != nil || !bot.Enabled {
		_ = p.store.UpdateMessageStatus(job.messageID, "failed", "机器人不存在或已停用")
		p.updateRuleReplyResultAsync(job.ruleID, "failed", "机器人不存在或已停用")
		slog.Warn("自动回复失败：机器人不可用", "bot_id", job.botID, "message_id", job.messageID)
		return
	}
	secret, err := p.box.Decrypt(bot.CorpSecretEnc)
	if err != nil || secret == "" || bot.CorpID == "" || bot.AgentID == 0 {
		_ = p.store.UpdateMessageStatus(job.messageID, "failed", "机器人配置不完整，无法发送自动回复")
		p.updateRuleReplyResultAsync(job.ruleID, "failed", "机器人配置不完整，无法发送自动回复")
		slog.Warn("自动回复失败：机器人凭据不完整", "bot_id", bot.ID, "message_id", job.messageID)
		return
	}
	sendOpts := wecom.SendOptions{
		MsgType: job.msgType,
		Content: job.content,
		ToUser:  job.to,
	}
	if job.msgType == "textcard" {
		sendOpts.Title = job.title
		sendOpts.Description = job.description
		sendOpts.URL = job.url
		sendOpts.BtnTxt = job.btnTxt
	}
	_, err = p.wecom.SendWithOptions(ctx, bot.ID, bot.CorpID, secret, bot.AgentID, sendOpts)
	if err != nil {
		human := wecom.HumanizeError(err)
		_ = p.store.UpdateMessageStatus(job.messageID, "failed", human)
		p.updateRuleReplyResultAsync(job.ruleID, "failed", human)
		slog.Warn("发送关键词自动回复失败", "error", err, "errcode_msg", human, "bot_id", bot.ID, "message_id", job.messageID)
		return
	}
	if err := p.store.UpdateMessageStatus(job.messageID, "sent", ""); err != nil {
		slog.Error("更新自动回复消息状态失败", "error", err, "message_id", job.messageID)
	}
	p.updateRuleReplyResultAsync(job.ruleID, "sent", "")
	slog.Info("关键词自动回复已发送", "bot_id", bot.ID, "message_id", job.messageID, "to", job.to)
}

// updateRuleReplyResultAsync 异步回写规则最近一次回复状态（失败仅记录日志，不阻塞发送流程）。
//
// 参数：ruleID 为规则 ID（0 表示忽略）；status 为 sent/failed；errMsg 为错误原因。
// 返回值：无。
func (p *Pipeline) updateRuleReplyResultAsync(ruleID int64, status, errMsg string) {
	if ruleID <= 0 {
		return
	}
	go func() {
		if err := p.store.UpdateKeywordRuleReplyResult(ruleID, status, errMsg); err != nil {
			slog.Error("更新规则最近回复状态失败", "error", err, "rule_id", ruleID)
		}
	}()
}

// recordRuleHitAsync 异步更新规则命中次数与最近命中时间。
//
// 参数：ruleID 为规则 ID。
// 返回值：无。
func (p *Pipeline) recordRuleHitAsync(ruleID int64) {
	if ruleID <= 0 {
		return
	}
	go func() {
		if err := p.store.IncrementKeywordRuleHit(ruleID); err != nil {
			slog.Error("更新规则命中统计失败", "error", err, "rule_id", ruleID)
		}
	}()
}

// enqueueOutbound 非阻塞投递一条自动回复任务。
//
// 参数：job 为自动回复任务。
// 返回值：入队成功返回 true；队列已满返回 false。
func (p *Pipeline) enqueueOutbound(job outboundJob) bool {
	select {
	case p.outQueue <- job:
		return true
	default:
		p.outboundDropped.Add(1)
		return false
	}
}

// process 处理单条入站任务：入库存档，匹配关键词并异步发送自动回复，再异步转发 webhook。
//
// 参数：job 为消息任务。
// 返回值：无。
func (p *Pipeline) process(job IncomingJob) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("处理入站消息发生 panic", "panic", r)
		}
	}()
	createdAt := job.ReceivedAt.UTC().Format(time.RFC3339)
	if job.ReceivedAt.IsZero() {
		createdAt = time.Now().UTC().Format(time.RFC3339)
	}
	msg := &store.Message{
		BotID:           job.BotID,
		Direction:       "in",
		MsgType:         job.MsgType,
		Sender:          job.From,
		Content:         job.Content,
		MediaID:         job.MediaID,
		Source:          "wecom",
		SourceLabel:     job.SourceLabel,
		SourceIP:        job.SourceIP,
		SourceUserAgent: job.SourceAgent,
		Status:          "received",
		Extra:           job.Extra,
		CreatedAt:       createdAt,
	}
	msgID, err := p.store.InsertMessage(msg)
	if err != nil {
		slog.Error("入站消息存档失败", "error", err, "bot_id", job.BotID)
		return
	}
	slog.Info("收到企业微信消息并已存档", "message_id", msgID, "from", job.From, "type", job.MsgType)

	// 入站媒体：存档后下载到本地媒体目录（图片/语音/视频/文件），失败只记录错误，不阻塞后续 webhook 转发。
	var eventMedia *webhook.MediaInfo
	mediaKind := inboundMediaKind(job.MsgType)
	if mediaKind != "" && strings.TrimSpace(job.MediaID) != "" {
		if saved, derr := p.downloadInboundMedia(job, msgID, mediaKind); derr != nil {
			slog.Warn("下载入站媒体失败", "error", derr, "bot_id", job.BotID, "message_id", msgID, "kind", mediaKind)
			failText := "图片下载失败："
			if mediaKind != "image" {
				failText = "媒体下载失败："
			}
			_ = p.store.UpdateMessageStatus(msgID, "received", failText+wecom.HumanizeError(derr))
			eventMedia = &webhook.MediaInfo{Available: false, MediaID: job.MediaID, Kind: mediaKind}
		} else if saved != nil {
			eventMedia = &webhook.MediaInfo{
				Available:      true,
				Kind:           saved.MediaKind,
				Mime:           saved.Mime,
				Size:           saved.Size,
				FileName:       saved.OriginalName,
				ThumbAvailable: saved.ThumbRelativePath != "",
			}
		}
	}

	// 自动回复 2.0：支持文本/图片触发、正则/任意消息、模板变量、静默时段、单人限频、冷却与转发开关。
	var autoReply *webhook.AutoReplyInfo
	suppressWebhook := false
	if job.MsgType != "event" && strings.TrimSpace(job.From) != "" {
		autoReply, suppressWebhook = p.handleAutoReply(job, msgID)
	}
	// 事件消息不参与自动回复，但仍按 type=event 转发给后端；通过 extra.event/event_key 区分具体事件。
	if suppressWebhook {
		slog.Info("命中规则设置为不转发 webhook，已跳过投递", "message_id", msgID, "bot_id", job.BotID)
		return
	}
	wh, err := p.store.GetWebhookByBot(job.BotID)
	if err != nil {
		if err != store.ErrNotFound {
			slog.Error("读取出站 webhook 配置失败", "error", err)
		}
		return
	}
	if !wh.Enabled || wh.URL == "" || wh.SecretEnc == "" {
		return
	}
	secret, err := p.box.Decrypt(wh.SecretEnc)
	if err != nil {
		slog.Error("解密 webhook 密钥失败", "error", err)
		return
	}
	if eventMedia != nil && eventMedia.Available {
		nowForSign := time.Now()
		eventMedia.DownloadURL = p.signedMediaURL(msgID, secret, nowForSign)
		if eventMedia.ThumbAvailable {
			eventMedia.ThumbURL = p.signedThumbURL(msgID, secret, nowForSign)
		}
	}
	body, err := webhook.BuildEvent(webhook.Event{
		Event:      "message.received",
		MessageID:  msgID,
		Bot:        job.BotRoute,
		From:       job.From,
		Type:       job.MsgType,
		Content:    job.Content,
		MediaID:    job.MediaID,
		ReceivedAt: createdAt,
		AutoReply:  autoReply,
		Media:      eventMedia,
		Extra:      webhook.ParseExtraFields(job.Extra),
	})
	if err != nil {
		slog.Error("序列化转发事件失败", "error", err)
		return
	}
	deliveryID, err := p.store.CreateDelivery(msgID, wh.ID)
	if err != nil {
		slog.Error("创建投递记录失败", "error", err)
		return
	}
	p.hook.DeliverAsync(deliveryID, wh.URL, secret, body)
}

// handleAutoReply 执行自动回复 2.0 流程：读取机器人设置、匹配规则、渲染模板、校验长度、预处理验证码并入队发送。
//
// 参数：job 为入站任务；inboundID 为已存档的入站消息 ID。
// 返回值：webhook 事件中的 auto_reply 摘要（未命中或未触发时为 nil）与是否抑制 webhook 转发。
func (p *Pipeline) handleAutoReply(job IncomingJob, inboundID int64) (*webhook.AutoReplyInfo, bool) {
	bot, err := p.store.GetActiveBotByID(job.BotID)
	if err != nil || !bot.Enabled {
		return nil, false
	}
	settings, err := p.store.GetAutoReplySettings(bot.ID)
	if err != nil {
		slog.Error("读取自动回复设置失败", "error", err, "bot_id", bot.ID)
		return nil, false
	}
	if !settings.Enabled {
		return nil, false
	}
	now := p.now()
	if inQuietHours(settings.QuietStart, settings.QuietEnd, now) {
		return nil, false
	}
	if p.overSenderLimit(bot.ID, job.From, settings.MaxRepliesPerHourPerSender, now) {
		slog.Info("发送者已达到每小时自动回复上限，跳过自动回复", "bot_id", bot.ID, "sender", job.From)
		return nil, false
	}
	rules := p.getKeywordRules(bot.ID)
	match := store.MatchRule(rules, job.Content, job.MsgType)
	if match == nil || match.Rule == nil {
		return nil, false
	}
	rule := match.Rule
	suppress := !rule.ForwardWebhook
	if !p.allowCooldown(bot.ID, job.From, rule, now) {
		return nil, suppress
	}
	// 渲染模板变量（回复内容与链接卡片各字段均支持 {{变量}}）。
	vars := BuildReplyVars(rule, match, job.From, bot.Name, bot.RouteSuffix, job.Content, now)
	replyContent := RenderTemplate(rule.ReplyContent, vars)
	replyTitle := RenderTemplate(rule.ReplyTitle, vars)
	replyDescription := RenderTemplate(rule.ReplyDescription, vars)
	replyURL := RenderTemplate(rule.ReplyURL, vars)
	replyBtnTxt := RenderTemplate(rule.ReplyBtnTxt, vars)
	extraMap := map[string]any{"rule_id": rule.ID, "rule_name": rule.Name}

	// 规则级 AI 回复：仅当全局 AI 已启用、已同意且配置完整时走 AI 异步生成；否则走原有静态回复。
	if aiCfg := p.getAIRuleConfig(rule.ID); aiCfg != nil && aiCfg.Enabled && p.aiClient != nil && p.aiClient.IsEnabled() {
		return p.handleAIReply(bot, job, inboundID, rule, aiCfg, vars,
			replyContent, replyTitle, replyDescription, replyURL, replyBtnTxt, suppress, now)
	}

	if verifyErr := validateRenderedReply(rule.ReplyType, replyContent, replyTitle, replyDescription, replyURL, replyBtnTxt); verifyErr != nil {
		slog.Warn("自动回复渲染后校验失败", "error", verifyErr, "bot_id", bot.ID, "rule_id", rule.ID)
		extraMap["failed_reason"] = verifyErr.Error()
		replyMsg := &store.Message{
			BotID: bot.ID, Direction: "out", MsgType: rule.ReplyType, Sender: job.From,
			Content: replyContent, Source: "keyword", SourceLabel: "自动回复规则「" + rule.Name + "」", Status: "failed", Error: verifyErr.Error(),
			ReplyTo: inboundID, Extra: ParseExtra(extraMap),
		}
		p.recordRuleHitAsync(rule.ID)
		p.updateRuleReplyResultAsync(rule.ID, "failed", verifyErr.Error())
		replyID, insertErr := p.store.InsertMessage(replyMsg)
		if insertErr != nil {
			slog.Error("创建失败的自动回复消息记录失败", "error", insertErr, "bot_id", bot.ID, "rule_id", rule.ID)
			return nil, suppress
		}
		return &webhook.AutoReplyInfo{RuleID: rule.ID, RuleName: rule.Name, MessageID: replyID, OK: false}, suppress
	}

	// 统一出站预处理：命中验证码时提取验证码并以纯文本重排。
	finalType, finalContent, captchaExtracted := PrepareOutgoing(bot, rule.ReplyType, replyContent)
	if captchaExtracted {
		extraMap["captcha_extracted"] = true
	}
	if rule.ReplyType == "textcard" {
		extraMap["title"] = replyTitle
		extraMap["description"] = replyDescription
		extraMap["url"] = replyURL
		extraMap["btntxt"] = replyBtnTxt
	}
	storedContent := finalContent
	if rule.ReplyType == "textcard" {
		storedContent = replyTitle
	}
	replyMsg := &store.Message{
		BotID: bot.ID, Direction: "out", MsgType: finalType, Sender: job.From,
		Content: storedContent, Source: "keyword", SourceLabel: "自动回复规则「" + rule.Name + "」", Status: "sending",
		ReplyTo: inboundID, Extra: ParseExtra(extraMap),
	}
	replyID, insertErr := p.store.InsertMessage(replyMsg)
	if insertErr != nil {
		slog.Error("创建自动回复消息记录失败", "error", insertErr, "bot_id", bot.ID, "rule_id", rule.ID)
		return nil, suppress
	}
	p.recordSenderReply(bot.ID, job.From, now)
	p.recordRuleHitAsync(rule.ID)
	queued := p.enqueueOutbound(outboundJob{
		botID: bot.ID, messageID: replyID, to: job.From,
		msgType: finalType, content: finalContent,
		title: replyTitle, description: replyDescription, url: replyURL, btnTxt: replyBtnTxt,
		ruleID: rule.ID,
	})
	if !queued {
		_ = p.store.UpdateMessageStatus(replyID, "failed", "自动回复队列已满，请稍后重试")
		p.updateRuleReplyResultAsync(rule.ID, "failed", "自动回复队列已满，请稍后重试")
		slog.Warn("自动回复队列已满，已标记失败", "bot_id", bot.ID, "message_id", replyID)
	}
	return &webhook.AutoReplyInfo{RuleID: rule.ID, RuleName: rule.Name, MessageID: replyID, OK: queued}, suppress
}

// inboundMediaKind 将入站消息类型映射为媒体种类（image/voice/video/file），非媒体消息返回空串。
//
// 参数：msgType 为企业微信消息类型。
// 返回值：媒体种类或空串。
func inboundMediaKind(msgType string) string {
	switch strings.ToLower(strings.TrimSpace(msgType)) {
	case "image":
		return "image"
	case "voice":
		return "voice"
	case "video", "shortvideo":
		return "video"
	case "file":
		return "file"
	default:
		return ""
	}
}

// downloadInboundMedia 使用机器人凭据下载入站媒体（图片/语音/视频/文件）并保存到本地媒体目录，同时写入 message_media。
// 视频若带缩略图素材 ID，会额外下载并保存为图片缩略图（失败仅告警，不影响主文件保存）。
//
// 参数：job 为入站任务；msgID 为已存档的消息 ID；kind 为媒体种类。
// 返回值：保存成功的媒体记录；下载/校验/保存失败返回 error。
func (p *Pipeline) downloadInboundMedia(job IncomingJob, msgID int64, kind string) (*store.MessageMedia, error) {
	if p.media == nil {
		return nil, fmt.Errorf("媒体存储未初始化")
	}
	if p.wecom == nil {
		return nil, fmt.Errorf("企业微信客户端未初始化")
	}
	bot, err := p.store.GetBotByID(job.BotID)
	if err != nil || !bot.Enabled {
		return nil, fmt.Errorf("机器人不存在或已停用")
	}
	secret, err := p.box.Decrypt(bot.CorpSecretEnc)
	if err != nil || secret == "" || bot.CorpID == "" {
		return nil, fmt.Errorf("机器人凭据不完整")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	data, _, filename, err := p.wecom.DownloadMedia(ctx, bot.ID, bot.CorpID, secret, job.MediaID)
	if err != nil {
		return nil, err
	}
	relPath, hash, mimeType, err := p.media.SaveMedia("inbound", data, kind, job.Format, filename)
	if err != nil {
		return nil, err
	}
	displayName := strings.TrimSpace(filename)
	if kind == "file" && strings.TrimSpace(job.FileName) != "" {
		// 企业微信文件中 XML 的 FileName 是用户可见的原始文件名，优先保留。
		displayName = strings.TrimSpace(job.FileName)
	}
	if displayName == "" {
		displayName = strings.TrimSpace(job.FileName)
	}
	if displayName != "" {
		displayName = media.SanitizeFilename(displayName)
	}
	thumbRel, thumbMime := "", ""
	if kind == "video" && strings.TrimSpace(job.ThumbMediaID) != "" {
		thumbCtx, thumbCancel := context.WithTimeout(context.Background(), 20*time.Second)
		tdata, _, _, terr := p.wecom.DownloadMedia(thumbCtx, bot.ID, bot.CorpID, secret, job.ThumbMediaID)
		thumbCancel()
		if terr != nil {
			slog.Warn("下载视频缩略图失败", "error", terr, "bot_id", job.BotID, "message_id", msgID)
		} else if trel, _, tmime, serr := p.media.Save("inbound", tdata); serr != nil {
			slog.Warn("保存视频缩略图失败", "error", serr, "bot_id", job.BotID, "message_id", msgID)
		} else {
			thumbRel, thumbMime = trel, tmime
		}
	}
	saved := &store.MessageMedia{
		MessageID:         msgID,
		RelativePath:      relPath,
		MediaKind:         kind,
		Mime:              mimeType,
		Size:              int64(len(data)),
		SHA256:            hash,
		OriginalName:      displayName,
		ThumbRelativePath: thumbRel,
		ThumbMime:         thumbMime,
	}
	if err := p.store.UpsertMessageMedia(saved); err != nil {
		return nil, fmt.Errorf("保存媒体记录失败: %w", err)
	}
	return saved, nil
}

// signedMediaURL 生成 webhook 事件中媒体的短时签名下载地址（有效期 1 小时）。
//
// 参数：messageID 为消息 ID；secret 为 webhook 签名密钥；now 为当前时间。
// 返回值：完整下载 URL；未配置站点根地址时返回空字符串。
func (p *Pipeline) signedMediaURL(messageID int64, secret string, now time.Time) string {
	return p.signedMediaURLWithScope("media", messageID, secret, now, "/api/v1/media/")
}

// signedThumbURL 生成 webhook 事件中媒体缩略图的短时签名下载地址（独立签名作用域，有效期 1 小时）。
//
// 参数：messageID 为消息 ID；secret 为 webhook 签名密钥；now 为当前时间。
// 返回值：完整缩略图 URL；未配置站点根地址时返回空字符串。
func (p *Pipeline) signedThumbURL(messageID int64, secret string, now time.Time) string {
	return p.signedMediaURLWithScope("media.thumb", messageID, secret, now, "/api/v1/media/")
}

// signedMediaURLWithScope 生成带指定 HMAC 作用域的短时签名媒体地址。
//
// 参数：scope 为签名作用域前缀（media 或 media.thumb）；messageID 为消息 ID；secret 为密钥；
// now 为当前时间；pathPrefix 为接口路径前缀。
// 返回值：完整 URL；未配置站点根地址时返回空字符串。
func (p *Pipeline) signedMediaURLWithScope(scope string, messageID int64, secret string, now time.Time, pathPrefix string) string {
	if p.publicBaseURL == "" {
		return ""
	}
	exp := now.Add(time.Hour).Unix()
	msgIDStr := strconv.FormatInt(messageID, 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(scope + "." + msgIDStr + "." + strconv.FormatInt(exp, 10)))
	sig := hex.EncodeToString(mac.Sum(nil))
	if scope == "media.thumb" {
		return fmt.Sprintf("%s%s%s/thumb?exp=%d&sig=%s", p.publicBaseURL, pathPrefix, msgIDStr, exp, sig)
	}
	return fmt.Sprintf("%s%s%s?exp=%d&sig=%s", p.publicBaseURL, pathPrefix, msgIDStr, exp, sig)
}

// SetPublicBaseURL 设置对外根地址（用于生成图片短时签名下载链接，供运行期/测试调整）。
//
// 参数：baseURL 为站点根地址。
// 返回值：无。
func (p *Pipeline) SetPublicBaseURL(baseURL string) {
	p.publicBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
}

// ProcessSync 同步处理一条任务，仅供测试使用，避免等待异步 worker。
//
// 参数：job 为消息任务。
// 返回值：无。
func (p *Pipeline) ProcessSync(job IncomingJob) {
	p.process(job)
}

// ParseExtra 将附加信息结构序列化为 JSON 字符串（失败时返回空字符串）。
//
// 参数：v 为任意可序列化结构。
// 返回值：JSON 字符串。
func ParseExtra(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// WaitForDelivery 在测试中轮询等待某条投递记录进入终态（success 或 failed）。
//
// 参数：ctx 为上下文；st 为存储层；deliveryID 为投递记录 ID。
// 返回值：最终投递记录与错误。
func WaitForDelivery(ctx context.Context, st *store.Store, deliveryID int64) (*store.Delivery, error) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		d, err := st.GetDelivery(deliveryID)
		if err != nil {
			return nil, err
		}
		if d.Status == "success" || d.Status == "failed" {
			return d, nil
		}
		select {
		case <-ctx.Done():
			return d, ctx.Err()
		case <-ticker.C:
		}
	}
}
