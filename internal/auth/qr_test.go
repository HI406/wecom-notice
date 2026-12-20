package auth

import (
	"strings"
	"testing"
)

// qrGoldenV4 是由标准二维码实现（Python qrcode，M 级纠错、自动掩码）生成的版本 4 黄金矩阵，用于校验编码器一致性。
var qrGoldenV4 = []string{
	"111111101101001001010111001111111",
	"100000101101101011000101001000001",
	"101110100010011000011010101011101",
	"101110101110100100000110101011101",
	"101110100000110011100011101011101",
	"100000100101100111011010001000001",
	"111111101010101010101010101111111",
	"000000001000101111000000000000000",
	"101101110101101111010111101001011",
	"001100000101110010010101011101101",
	"110001110111110011000101101001011",
	"011000000111000110011001101001000",
	"000000100101101100010111110111011",
	"000111010101111001000111110101110",
	"000010101011101010010100111111000",
	"110111000001010100100110001001111",
	"100100110101101001101010001011110",
	"111111001010010101001001111110011",
	"101000111111101111101010100100110",
	"101010000111100001110011100100001",
	"111110101111101101001000100000100",
	"110100000101100111001111101001001",
	"001101100001111000101111010111111",
	"011110011110111010011000101010001",
	"101011100010001001000010111111001",
	"000000001000001111010100100011000",
	"111111101110111011011011101011000",
	"100000101001011110010111100011110",
	"101110100100101011101101111110101",
	"101110101011010001111001110101101",
	"101110101100000101001111001001000",
	"100000100110101001111010111100001",
	"111111101110101001110001000111100",
}

// TestEncodeQRCodeMatrixMatchesReference 验证版本 4 二维码矩阵与标准参考实现逐模块一致（含掩码选择与纠错码）。
func TestEncodeQRCodeMatrixMatchesReference(t *testing.T) {
	const content = "otpauth://totp/WeCom%20Notice:admin?secret=JBSWY3DPEHPK3PXP"
	q, err := encodeQRCode([]byte(content))
	if err != nil {
		t.Fatalf("编码二维码失败: %v", err)
	}
	if q.version != 4 || q.size != 33 {
		t.Fatalf("应选择版本 4（33×33），实际 version=%d size=%d", q.version, q.size)
	}
	for y := 0; y < q.size; y++ {
		var row strings.Builder
		for x := 0; x < q.size; x++ {
			if q.modules[y][x] {
				row.WriteByte('1')
			} else {
				row.WriteByte('0')
			}
		}
		if row.String() != qrGoldenV4[y] {
			t.Fatalf("第 %d 行矩阵与参考不一致:\n得到 %s\n期望 %s", y, row.String(), qrGoldenV4[y])
		}
	}
}

// TestEncodeQRCodeSVGAndLimits 验证长 otpauth 链接（版本 7/8）、SVG 结构以及空内容与超长内容错误处理。
func TestEncodeQRCodeSVGAndLimits(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantVer int
	}{
		{"v7_with_32_user", "otpauth://totp/WeCom%20Notice:abcdefghijklmnopqrstuvwxyzabcdef?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", 6},
		{"near_v7_limit", "otpauth://totp/WeCom%20Notice:abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwx?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", 7},
		{"v8_with_params", "otpauth://totp/WeCom%20Notice:admin?algorithm=SHA1&digits=6&issuer=WeCom%20Notice&period=30&secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", 8},
	}
	for _, tc := range cases {
		q, err := encodeQRCode([]byte(tc.content))
		if err != nil {
			t.Fatalf("%s: 编码失败: %v", tc.name, err)
		}
		if q.version != tc.wantVer {
			t.Fatalf("%s: 期望版本 %d，实际 %d（长度 %d）", tc.name, tc.wantVer, q.version, len(tc.content))
		}
		svg, err := EncodeQRCodeSVG(tc.content)
		if err != nil {
			t.Fatalf("%s: 生成 SVG 失败: %v", tc.name, err)
		}
		dim := q.size + 8
		if !strings.HasPrefix(svg, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 `) ||
			!strings.Contains(svg, `<path fill="#000000" d="M`) || !strings.HasSuffix(svg, `"/></svg>`) {
			t.Fatalf("%s: SVG 结构异常: %.120s", tc.name, svg)
		}
		if !strings.Contains(svg, " 0 "+itoa(dim)+" "+itoa(dim)+`"`) {
			t.Fatalf("%s: 期望带 4 模块静区的尺寸 %d，SVG 头部: %.80s", tc.name, dim, svg)
		}
	}
	if _, err := EncodeQRCodeSVG(""); err == nil {
		t.Fatal("空内容应返回错误")
	}
	if _, err := EncodeQRCodeSVG(strings.Repeat("a", 200)); err == nil {
		t.Fatal("超长内容应返回错误")
	}
}

// itoa 将非负整数转为十进制字符串，仅用于测试断言。
//
// 参数：v 为非负整数。
// 返回值：十进制字符串。
func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
