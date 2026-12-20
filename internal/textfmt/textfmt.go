// Package textfmt 提供发往微信前的文本预处理能力：识别短信/邮件中的验证码，并按“验证码 + 两空行 + 原文”重排为纯文本。
package textfmt

import (
	"strings"
	"unicode"
)

const (
	// MaxTextBytes 是企业微信应用消息 text 类型的内容字节上限。
	MaxTextBytes = 2048
	// maxAfterWindow 是关键词之后查找验证码候选的最大字符距离（按 rune 计）。
	maxAfterWindow = 40
	// maxBeforeWindow 是关键词之前查找验证码候选的最大字符距离（按 rune 计）。
	maxBeforeWindow = 20
)

// strongKeywords 是强验证码关键词（统一小写；中文按子串匹配，英文按单词边界匹配）。
var strongKeywords = []string{
	"验证码", "校验码", "动态码", "动态密码", "确认码", "安全码", "认证码", "登录码", "激活码", "短信验证码",
	"verification code", "verify code", "security code", "auth code", "one-time code", "one time code", "otp", "passcode",
}

// weakKeywords 是弱关键词（如英文 code、PIN），仅在附近没有强关键词命中时作为兜底。
var weakKeywords = []string{"code", "pin"}

// nonCodeUnits 是数字后紧跟时表示时间/金额/数量/号码等非验证码语义的单位词（按长度降序优先匹配）。
var nonCodeUnits = []string{
	"分钟", "小时", "个月", "公里", "千克", "积分",
	"年", "月", "日", "天", "周", "个", "次", "人", "号", "元", "角", "分", "点", "万", "亿",
	"条", "位", "套", "台", "件", "张", "页", "楼", "层", "室", "米", "秒", "%", "kg", "mb", "gb", "kb", "g",
}

// keywordOccurrence 表示一次关键词在文本中的位置（rune 下标，左闭右开）。
type keywordOccurrence struct {
	start  int
	end    int
	strong bool
}

// ExtractCaptcha 从文本中提取验证码；仅返回验证码本身，不包含任何标签。
//
// 参数：text 为原始短信/邮件文本（可包含多种换行符与首尾空白）。
// 返回值：识别到的验证码（保留原大小写）与是否命中；未命中时返回空字符串与 false。
func ExtractCaptcha(text string) (string, bool) {
	normalized := normalizeText(text)
	if normalized == "" {
		return "", false
	}
	runes := []rune(normalized)
	lower := make([]rune, len(runes))
	for i, r := range runes {
		lower[i] = unicode.ToLower(r)
	}
	occurrences := collectKeywordOccurrences(lower)
	if len(occurrences) == 0 {
		return "", false
	}

	type scoredCandidate struct {
		text  string
		score int
		start int
	}
	var bestStrong, bestWeak *scoredCandidate
	consider := func(dst **scoredCandidate, cand scoredCandidate) {
		if *dst == nil || cand.score > (*dst).score || (cand.score == (*dst).score && cand.start < (*dst).start) {
			copyCand := cand
			*dst = &copyCand
		}
	}

	for i := 0; i < len(runes); {
		if !isASCIIAlnum(runes[i]) {
			i++
			continue
		}
		j := i
		for j < len(runes) && isASCIIAlnum(runes[j]) {
			j++
		}
		if isValidCandidate(runes, lower, i, j) {
			strongScore, weakScore := scoreCandidate(runes, occurrences, i, j)
			token := string(runes[i:j])
			if strongScore > 0 {
				consider(&bestStrong, scoredCandidate{text: token, score: strongScore, start: i})
			} else if weakScore > 0 {
				consider(&bestWeak, scoredCandidate{text: token, score: weakScore, start: i})
			}
		}
		i = j
	}
	if bestStrong != nil {
		return bestStrong.text, true
	}
	if bestWeak != nil {
		return bestWeak.text, true
	}
	return "", false
}

// FormatCaptchaMessage 在命中验证码时按“验证码 + 两个空行 + 原文”重排文本。
//
// 参数：text 为待发送的原始文本。
// 返回值：重排后的文本（未命中或超长时返回原文）、验证码与是否命中。
// 说明：若原文已经是重排后的形态（首行验证码 + 两个空行 + 后续正文包含同一验证码），直接原样返回，保证幂等；
// 重排后按 UTF-8 字节数超过企业微信 text 上限（2048 字节）时不做重排，避免截断原文丢失信息。
func FormatCaptchaMessage(text string) (formatted string, code string, found bool) {
	original := normalizeText(text)
	if original == "" {
		return text, "", false
	}
	if existing, ok := alreadyFormatted(original); ok {
		return original, existing, true
	}
	extracted, ok := ExtractCaptcha(original)
	if !ok {
		return text, "", false
	}
	out := extracted + "\n\n\n" + original
	if len([]byte(out)) > MaxTextBytes {
		return text, "", false
	}
	return out, extracted, true
}

// normalizeText 统一换行符（CRLF/CR 转为 LF）并去除首尾空白。
//
// 参数：text 为原始文本。
// 返回值：规范化后的文本。
func normalizeText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.TrimSpace(text)
}

// alreadyFormatted 判断文本是否已经是“首行验证码 + 两个空行 + 原文”的重排形态。
//
// 参数：text 为规范化后的文本。
// 返回值：命中的验证码与是否为重排形态。
func alreadyFormatted(text string) (string, bool) {
	idx := strings.Index(text, "\n\n\n")
	if idx <= 0 {
		return "", false
	}
	first := text[:idx]
	if strings.ContainsAny(first, "\n\r") {
		return "", false
	}
	runes := []rune(first)
	if !isCodeTokenShape(runes) {
		return "", false
	}
	rest := text[idx+3:]
	if strings.Contains(rest, first) {
		return first, true
	}
	return "", false
}

// isCodeTokenShape 判断字符串是否满足验证码形态（4～8 位字母数字且至少包含一个数字）。
//
// 参数：runes 为待判断的字符切片。
// 返回值：满足形态返回 true。
func isCodeTokenShape(runes []rune) bool {
	if len(runes) < 4 || len(runes) > 8 {
		return false
	}
	digits := 0
	for _, r := range runes {
		if !isASCIIAlnum(r) {
			return false
		}
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	return digits > 0
}

// collectKeywordOccurrences 在已转为小写的文本中查找全部强/弱关键词出现位置。
//
// 参数：lower 为小写化的 rune 切片。
// 返回值：关键词出现位置列表。
func collectKeywordOccurrences(lower []rune) []keywordOccurrence {
	var out []keywordOccurrence
	add := func(keywords []string, strong bool) {
		for _, kw := range keywords {
			pattern := []rune(kw)
			if len(pattern) == 0 {
				continue
			}
			asciiWord := isASCIIOnly(kw)
			for _, pos := range findOccurrences(lower, pattern) {
				if asciiWord {
					if pos[0] > 0 && isASCIIAlnum(lower[pos[0]-1]) {
						continue
					}
					if pos[1] < len(lower) && isASCIIAlnum(lower[pos[1]]) {
						continue
					}
				}
				out = append(out, keywordOccurrence{start: pos[0], end: pos[1], strong: strong})
			}
		}
	}
	add(strongKeywords, true)
	add(weakKeywords, false)
	return out
}

// findOccurrences 查找 pattern 在 text 中所有不重叠的出现位置（返回 [start,end] 切片）。
//
// 参数：text 为源 rune 切片；pattern 为目标 rune 切片。
// 返回值：位置列表。
func findOccurrences(text, pattern []rune) [][2]int {
	var out [][2]int
	plen := len(pattern)
	for i := 0; i+plen <= len(text); i++ {
		matched := true
		for j := 0; j < plen; j++ {
			if text[i+j] != pattern[j] {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, [2]int{i, i + plen})
		}
	}
	return out
}

// isValidCandidate 校验 alnum 串 [start,end) 是否可视为验证码候选。
//
// 参数：runes 为原文 rune 切片；lower 为小写化切片；start/end 为候选区间（左闭右开）。
// 返回值：满足长度、组成、边界与非单位词条件返回 true。
func isValidCandidate(runes, lower []rune, start, end int) bool {
	if !isCodeTokenShape(runes[start:end]) {
		return false
	}
	// 边界：避免从链接、文件名、订单号、手机号中截取片段。
	if start > 0 && isForbiddenLeftNeighbor(runes[start-1]) {
		return false
	}
	if end < len(runes) && isForbiddenRightNeighbor(runes[end]) {
		return false
	}
	// 紧跟时间/金额/数量等单位词的数字不视为验证码（例如“5分钟”“2026年”“100元”）。
	tail := lower[end:]
	for _, unit := range nonCodeUnits {
		unitRunes := []rune(unit)
		if len(tail) >= len(unitRunes) {
			matched := true
			for k := range unitRunes {
				if tail[k] != unitRunes[k] {
					matched = false
					break
				}
			}
			if matched {
				return false
			}
		}
	}
	return true
}

// scoreCandidate 计算候选验证码的得分：分别返回强关键词得分与弱关键词得分（0 表示不在窗口内）。
//
// 参数：runes 为原文 rune 切片；occurrences 为关键词出现位置；start/end 为候选区间。
// 返回值：强关键词得分与弱关键词得分。
func scoreCandidate(runes []rune, occurrences []keywordOccurrence, start, end int) (strongScore, weakScore int) {
	for _, occ := range occurrences {
		var score int
		if occ.end <= start {
			// 关键词在候选之前：优先且窗口更大。
			distance := start - occ.end
			window := maxAfterWindow
			base := 100
			if !occ.strong {
				window = 20
				base = 50
			}
			if distance <= window {
				score = base - distance + separatorBonus(string(runes[occ.end:start]))
			}
		} else if occ.start >= end {
			// 关键词在候选之后：窗口更小、权重略低。
			distance := occ.start - end
			window := maxBeforeWindow
			base := 80
			if !occ.strong {
				window = 10
				base = 35
			}
			if distance <= window {
				score = base - distance + separatorBonus(string(runes[end:occ.start]))
			}
		}
		if score <= 0 {
			continue
		}
		if occ.strong {
			if score > strongScore {
				strongScore = score
			}
		} else if score > weakScore {
			weakScore = score
		}
	}
	return strongScore, weakScore
}

// separatorBonus 计算关键词与候选之间连接符的加分（如“是/为/：/:/=/is”）。
//
// 参数：sep 为关键词与候选之间的文本。
// 返回值：加分值（0、5 或 30）。
func separatorBonus(sep string) int {
	cleaned := strings.TrimSpace(sep)
	if cleaned == "" {
		return 5
	}
	plain := strings.TrimSpace(strings.Trim(cleaned, "：:=＝"))
	lower := strings.ToLower(plain)
	switch {
	case plain == "是" || plain == "为" || lower == "is" || lower == "are":
		return 30
	case cleaned == "：" || cleaned == ":" || cleaned == "=" || cleaned == "＝":
		return 30
	default:
		return 0
	}
}

// isASCIIAlnum 判断 rune 是否为 ASCII 字母或数字。
//
// 参数：r 为待判断字符。
// 返回值：是 ASCII 字母或数字返回 true。
func isASCIIAlnum(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// isASCIIOnly 判断字符串是否只包含 ASCII 字符（用于决定是否按单词边界匹配关键词）。
//
// 参数：s 为待判断字符串。
// 返回值：全部为 ASCII 字符返回 true。
func isASCIIOnly(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

// isForbiddenLeftNeighbor 判断候选左侧紧邻字符是否属于链接/文件名/编号分隔符（出现则拒绝该候选）。
//
// 参数：r 为左侧紧邻字符。
// 返回值：属于禁止字符返回 true。
func isForbiddenLeftNeighbor(r rune) bool {
	switch r {
	case '/', '.', '_', '@', '-', '+', '\\':
		return true
	}
	return false
}

// isForbiddenRightNeighbor 判断候选右侧紧邻字符是否属于链接/文件名分隔符（出现则拒绝该候选；允许句末的英文句点）。
//
// 参数：r 为右侧紧邻字符。
// 返回值：属于禁止字符返回 true。
func isForbiddenRightNeighbor(r rune) bool {
	switch r {
	case '/', '_', '@', '-', '+', '\\':
		return true
	}
	return false
}
