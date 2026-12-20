package textfmt

import (
	"strings"
	"testing"
)

// TestExtractCaptcha 覆盖常见中文/英文验证码句式、多数字干扰与不应命中的场景。
func TestExtractCaptcha(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
		ok   bool
	}{
		{name: "腾讯科技短信", text: "【腾讯科技】您本次的腾讯统一身份验证码是473208，请在5分钟内完成验证。如非本人操作，请联系管理员。", want: "473208", ok: true},
		{name: "全角冒号", text: "【某应用】您的验证码：165511，5分钟内有效。", want: "165511", ok: true},
		{name: "中文为", text: "您的验证码为123456", want: "123456", ok: true},
		{name: "英文 verification code", text: "Your verification code is 654321", want: "654321", ok: true},
		{name: "OTP 字母数字混合", text: "OTP: A1b2C3", want: "A1b2C3", ok: true},
		{name: "验证码在关键词之前", text: "123456是您的验证码，请勿泄露", want: "123456", ok: true},
		{name: "忽略订单号与时间", text: "您的验证码为123456，订单号987654321012，有效期5分钟", want: "123456", ok: true},
		{name: "动态密码", text: "动态密码 884213，请妥善保管", want: "884213", ok: true},
		{name: "弱关键词 code", text: "Your code: 7788", want: "7788", ok: true},
		{name: "弱关键词 PIN", text: "PIN: 4821", want: "4821", ok: true},
		{name: "手机号与金额不截取", text: "验证码已发送至13800138000，验证码是 246810，手续费10元", want: "246810", ok: true},
		{name: "无关键词不处理", text: "服务器端口 8080 已开放，订单号 123456", want: "", ok: false},
		{name: "链接不截取", text: "验证码见链接 https://example.com/verify/123456 , 请打开查看", want: "", ok: false},
		{name: "超长订单号不截取", text: "验证码订单号123456789012", want: "", ok: false},
		{name: "空文本", text: "   ", want: "", ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ExtractCaptcha(tc.text)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("ExtractCaptcha(%q) = (%q, %v)，期望 (%q, %v)", tc.text, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestFormatCaptchaMessage 覆盖重排格式、换行规范化、幂等与超长保护。
func TestFormatCaptchaMessage(t *testing.T) {
	raw := "【腾讯科技】您本次的腾讯统一身份验证码是473208，请在5分钟内完成验证。如非本人操作，请联系管理员。"
	want := "473208\n\n\n" + raw
	formatted, code, found := FormatCaptchaMessage(raw)
	if !found || code != "473208" || formatted != want {
		t.Fatalf("重排结果不正确: found=%v code=%q formatted=%q", found, code, formatted)
	}
	if strings.Count(strings.SplitN(formatted, "473208", 2)[1], "\n") < 3 {
		t.Fatalf("验证码与原文之间应有两个空行: %q", formatted)
	}
	// 幂等：二次处理应原样返回。
	again, code2, found2 := FormatCaptchaMessage(formatted)
	if !found2 || code2 != "473208" || again != formatted {
		t.Fatalf("二次处理应保持原样: found=%v code=%q again=%q", found2, code2, again)
	}
	// CRLF 与首尾空白规范化。
	crlf := "  您的验证码是 112233\r\n请勿泄露  "
	got, code3, ok3 := FormatCaptchaMessage(crlf)
	if !ok3 || code3 != "112233" {
		t.Fatalf("CRLF 文本应识别验证码: ok=%v code=%q", ok3, code3)
	}
	if strings.Contains(got, "\r") || !strings.HasSuffix(got, "请勿泄露") {
		t.Fatalf("换行与首尾空白未规范化: %q", got)
	}
	// 未命中时返回原文。
	plain := "今天天气不错 123456"
	if f, c, ok := FormatCaptchaMessage(plain); ok || f != plain || c != "" {
		t.Fatalf("无验证码文本不应改动: f=%q c=%q ok=%v", f, c, ok)
	}
	// 格式化后超过 2048 字节则不重排。
	long := "您的验证码是 998877，" + strings.Repeat("这是一段很长的短信原文用于测试超长保护。", 100)
	if f, _, ok := FormatCaptchaMessage(long); ok || f != long {
		t.Fatalf("超长文本不应重排: ok=%v len=%d", ok, len(f))
	}
}
