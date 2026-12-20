package httpapi

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"wecom-notice/internal/store"
)

// botAccessEntry 是成员机器人权限的短时缓存项（10 秒 TTL，权限变更时主动失效）。
type botAccessEntry struct {
	all     bool
	ids     []int64
	expires time.Time
}

// botAccess 返回账号是否可访问全部机器人以及被授权的机器人 ID 列表。
// 管理员始终可访问全部；成员没有任何授权记录时兼容旧行为（可访问全部）。
//
// 参数：user 为当前账号。
// 返回值：all 是否全部可访问；ids 被授权的机器人 ID；err 查询错误。
func (s *Server) botAccess(user *store.User) (bool, []int64, error) {
	if user == nil {
		return false, nil, nil
	}
	if user.Role == "admin" {
		return true, nil, nil
	}
	now := time.Now()
	s.permMu.Lock()
	if entry, ok := s.permCache[user.ID]; ok && now.Before(entry.expires) {
		all, ids := entry.all, append([]int64{}, entry.ids...)
		s.permMu.Unlock()
		return all, ids, nil
	}
	s.permMu.Unlock()
	ids, err := s.store.ListUserBotIDs(user.ID)
	if err != nil {
		return false, nil, err
	}
	all := len(ids) == 0
	s.permMu.Lock()
	if s.permCache == nil {
		s.permCache = make(map[int64]botAccessEntry)
	}
	s.permCache[user.ID] = botAccessEntry{all: all, ids: ids, expires: now.Add(10 * time.Second)}
	s.permMu.Unlock()
	return all, ids, nil
}

// invalidateUserBotAccess 使指定账号的机器人权限缓存立即失效（授权或账号变更后调用）。
//
// 参数：userID 为账号 ID。
// 返回值：无。
func (s *Server) invalidateUserBotAccess(userID int64) {
	s.permMu.Lock()
	delete(s.permCache, userID)
	s.permMu.Unlock()
}

// invalidateAllBotAccess 清空所有账号的机器人权限缓存（机器人删除等全局变更后调用）。
//
// 参数：无。
// 返回值：无。
func (s *Server) invalidateAllBotAccess() {
	s.permMu.Lock()
	s.permCache = make(map[int64]botAccessEntry)
	s.permMu.Unlock()
}

// containsBotID 判断机器人 ID 是否在列表中。
//
// 参数：ids 为 ID 列表；target 为目标 ID。
// 返回值：存在返回 true。
func containsBotID(ids []int64, target int64) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

// canAccessBotID 判断账号是否有权访问指定机器人。
//
// 参数：user 为账号；botID 为机器人 ID。
// 返回值：允许返回 true；查询失败按拒绝处理并记录日志。
func (s *Server) canAccessBotID(user *store.User, botID int64) bool {
	all, ids, err := s.botAccess(user)
	if err != nil {
		slog.Error("读取成员机器人权限失败", "error", err, "user_id", user.ID)
		return false
	}
	return all || containsBotID(ids, botID)
}

// checkBotAccess 校验当前请求登录账号是否有权访问指定机器人，无权时写入 403。
//
// 参数：w 为响应写入器；r 为请求；bot 为机器人。
// 返回值：允许或无需校验（非登录态）返回 true；拒绝返回 false。
func (s *Server) checkBotAccess(w http.ResponseWriter, r *http.Request, bot *store.Bot) bool {
	if bot == nil {
		return false
	}
	user, _, err := s.currentUser(r)
	if err != nil || user == nil {
		// 无登录态的接口（如公开推送、签名下载）不在此处做成员权限判断。
		return true
	}
	if !s.canAccessBotID(user, bot.ID) {
		writeErr(w, http.StatusForbidden, "当前账号没有访问该机器人的权限")
		return false
	}
	return true
}

// firstAccessibleBot 在成员被授权的机器人中挑选第一个可用机器人（用于未指定 bot_id 的默认选择）。
//
// 参数：ids 为被授权机器人 ID 列表。
// 返回值：可用机器人与是否找到。
func (s *Server) firstAccessibleBot(ids []int64) (*store.Bot, bool) {
	for _, id := range ids {
		bot, err := s.store.GetActiveBotByID(id)
		if err == nil && bot != nil && bot.Enabled {
			return bot, true
		}
	}
	return nil, false
}

// filterBotsForUser 根据成员授权过滤机器人列表。
//
// 参数：user 为账号；bots 为原始机器人列表。
// 返回值：过滤后的列表与权限查询错误。
func (s *Server) filterBotsForUser(user *store.User, bots []store.Bot) ([]store.Bot, error) {
	all, ids, err := s.botAccess(user)
	if err != nil {
		return nil, err
	}
	if all {
		return bots, nil
	}
	out := make([]store.Bot, 0, len(bots))
	for i := range bots {
		if containsBotID(ids, bots[i].ID) {
			out = append(out, bots[i])
		}
	}
	return out, nil
}

// normalizeBotIDList 去重并过滤非法机器人 ID。
//
// 参数：ids 为输入 ID 列表。
// 返回值：去重后的合法 ID 列表。
func normalizeBotIDList(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// parseBotIDListQuery 解析逗号分隔的机器人 ID 列表查询参数（用于导出/筛选）。
//
// 参数：raw 为原始字符串。
// 返回值：机器人 ID 列表。
func parseBotIDListQuery(raw string) []int64 {
	out := make([]int64, 0)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if id, err := strconv.ParseInt(part, 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out
}
