package store

import (
	"errors"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// maxRegexMatchBytes 是正则匹配前对入站文本截断的字节上限，防止异常长文本消耗 CPU。
const maxRegexMatchBytes = 4096

// KeywordMatch 描述一次自动回复规则匹配的结果（含捕获组与正则命中情况）。
type KeywordMatch struct {
	Rule      *KeywordRule `json:"rule,omitempty"`
	Match0    string       `json:"match0"`               // 整段匹配：正则 full match / 命中的关键词 / [图片]
	Captures  []string     `json:"captures"`             // 正则捕获组 1～9（未参与匹配为空串）
	RegexHits []bool       `json:"regex_hits,omitempty"` // 正则模式下每个表达式是否命中
}

// 正则表达式编译缓存（内容寻址，规则修改后表达式变化会自然生成新键，无需显式失效）。
var (
	regexCacheMu sync.Mutex
	regexCache   = make(map[string]*regexp.Regexp)
)

// CompileUserRegex 编译用户填写的正则表达式（RE2 语法），并缓存结果供运行期匹配复用。
//
// 参数：expr 为正则表达式原文；caseInsensitive 为是否忽略英文大小写（用 (?i:...) 包装）。
// 返回值：编译后的正则；语法错误返回 error。
func CompileUserRegex(expr string, caseInsensitive bool) (*regexp.Regexp, error) {
	pattern := expr
	if caseInsensitive {
		pattern = "(?i:" + expr + ")"
	}
	regexCacheMu.Lock()
	cached, ok := regexCache[pattern]
	regexCacheMu.Unlock()
	if ok {
		if cached == nil {
			return nil, errors.New("正则表达式语法不正确")
		}
		return cached, nil
	}
	compiled, err := regexp.Compile(pattern)
	regexCacheMu.Lock()
	if len(regexCache) > 4096 {
		regexCache = make(map[string]*regexp.Regexp)
	}
	if err != nil {
		regexCache[pattern] = nil
	} else {
		regexCache[pattern] = compiled
	}
	regexCacheMu.Unlock()
	return compiled, err
}

// MatchRule 按优先级顺序匹配第一条命中的启用规则（支持 exact/contains/prefix/regex/all 与触发消息类型）。
//
// 参数：rules 为规则列表（内部按 priority ASC, id ASC 排序副本）；text 为入站文本内容；
// msgType 为消息类型（text / image 等，其它类型不触发自动回复）。
// 返回值：命中详情；未命中返回 nil。
func MatchRule(rules []KeywordRule, text, msgType string) *KeywordMatch {
	msgType = strings.ToLower(strings.TrimSpace(msgType))
	if msgType == "" {
		msgType = "text"
	}
	if msgType != "text" && msgType != "image" {
		return nil
	}
	if len(rules) == 0 {
		return nil
	}
	candidate := strings.TrimSpace(text)
	if msgType == "image" && candidate == "" {
		candidate = "[图片]"
	}
	sorted := make([]KeywordRule, len(rules))
	copy(sorted, rules)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority < sorted[j].Priority
		}
		return sorted[i].ID < sorted[j].ID
	})
	for i := range sorted {
		rule := &sorted[i]
		if !rule.Enabled || !ruleHasReply(rule) {
			continue
		}
		if !triggerMatches(rule.TriggerType, msgType) {
			continue
		}
		if m := matchSingleRule(rule, candidate); m != nil {
			m.Rule = rule
			return m
		}
	}
	return nil
}

// ruleHasReply 判断规则是否具备可发送的回复内容（链接卡片只需标题与链接）。
//
// 参数：rule 为规则。
// 返回值：可回复返回 true。
func ruleHasReply(rule *KeywordRule) bool {
	if strings.EqualFold(strings.TrimSpace(rule.ReplyType), "textcard") {
		return strings.TrimSpace(rule.ReplyTitle) != "" && strings.TrimSpace(rule.ReplyURL) != ""
	}
	return strings.TrimSpace(rule.ReplyContent) != ""
}

// triggerMatches 判断规则的触发消息类型是否匹配当前消息类型。
//
// 参数：trigger 为规则触发类型（text/image/any，空视为 text）；msgType 为当前消息类型。
// 返回值：匹配返回 true。
func triggerMatches(trigger, msgType string) bool {
	trigger = strings.ToLower(strings.TrimSpace(trigger))
	if trigger == "" {
		trigger = "text"
	}
	switch trigger {
	case "any":
		return msgType == "text" || msgType == "image"
	case "image":
		return msgType == "image"
	default:
		return msgType == "text"
	}
}

// matchSingleRule 对单条规则执行匹配。
//
// 参数：rule 为规则；candidate 为待匹配文本（图片消息为空时已替换为 [图片]）。
// 返回值：匹配结果；未命中返回 nil。
func matchSingleRule(rule *KeywordRule, candidate string) *KeywordMatch {
	matchType := strings.ToLower(strings.TrimSpace(rule.MatchType))
	if matchType == "" {
		matchType = "contains"
	}
	switch matchType {
	case "all":
		return &KeywordMatch{Match0: candidate, Captures: []string{}}
	case "regex":
		if len(rule.Keywords) == 0 {
			return nil
		}
		text := truncateUTF8Bytes(candidate, maxRegexMatchBytes)
		hits := make([]bool, len(rule.Keywords))
		var first *KeywordMatch
		for idx, expr := range rule.Keywords {
			expr = strings.TrimSpace(expr)
			if expr == "" {
				continue
			}
			compiled, err := CompileUserRegex(expr, rule.CaseInsensitive)
			if err != nil {
				slog.Warn("自动回复规则正则表达式无效，已跳过该表达式", "rule_id", rule.ID, "error", err)
				continue
			}
			sub := compiled.FindStringSubmatch(text)
			if sub == nil {
				continue
			}
			hits[idx] = true
			if first == nil {
				captures := make([]string, 9)
				for c := 1; c < len(sub) && c <= 9; c++ {
					captures[c-1] = sub[c]
				}
				full := ""
				if len(sub) > 0 {
					full = sub[0]
				}
				first = &KeywordMatch{Match0: full, Captures: captures}
			}
		}
		if first == nil {
			return nil
		}
		first.RegexHits = hits
		return first
	default: // exact / contains / prefix
		if len(rule.Keywords) == 0 {
			return nil
		}
		text := candidate
		if rule.CaseInsensitive {
			text = strings.ToLower(text)
		}
		for _, kw := range rule.Keywords {
			kw = strings.TrimSpace(kw)
			if kw == "" {
				continue
			}
			matchedKeyword := kw
			if rule.CaseInsensitive {
				kw = strings.ToLower(kw)
			}
			var matched bool
			switch matchType {
			case "exact":
				matched = text == kw
			case "prefix":
				matched = strings.HasPrefix(text, kw)
			default:
				matched = strings.Contains(text, kw)
			}
			if matched {
				return &KeywordMatch{Match0: matchedKeyword, Captures: []string{}}
			}
		}
		return nil
	}
}

// truncateUTF8Bytes 按 UTF-8 字节上限截断字符串，保证不切断多字节字符。
//
// 参数：s 为原始字符串；maxBytes 为字节上限。
// 返回值：截断后的字符串。
func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
