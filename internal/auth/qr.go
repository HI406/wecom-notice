package auth

import (
	"fmt"
	"strings"
)

// qrMaxVersion 是内置二维码编码器支持的最大版本（版本 8 的 M 级字节容量为 152 字节，足够容纳 otpauth URL）。
const qrMaxVersion = 8

// qrRawCodewords 记录版本 1～8 的纠错前总码字数（数据码字 + 纠错码字）。
var qrRawCodewords = [...]int{0, 26, 44, 70, 100, 134, 172, 196, 242}

// qrECPerBlockM 记录 M 级纠错下版本 1～8 每块纠错码字数。
var qrECPerBlockM = [...]int{0, 10, 16, 26, 18, 24, 16, 18, 22}

// qrBlocksM 记录 M 级纠错下版本 1～8 的分块数量。
var qrBlocksM = [...]int{0, 1, 1, 1, 2, 2, 4, 4, 4}

// qrAlignCenters 记录版本 1～8 的校正图形中心坐标。
var qrAlignCenters = [...][]int{
	{},
	{},
	{6, 18},
	{6, 22},
	{6, 26},
	{6, 30},
	{6, 34},
	{6, 22, 38},
	{6, 24, 42},
}

// qrCode 保存二维码矩阵与生成过程中的功能模块标记。
type qrCode struct {
	size       int
	version    int
	mask       int
	modules    [][]bool
	isFunction [][]bool
}

// EncodeQRCodeSVG 将文本按字节模式、M 级纠错编码为紧凑的内联 SVG 二维码（带 4 模块静区）。
//
// 参数：content 为待编码文本（UTF-8 字节，最长约 152 字节）。
// 返回值：SVG 字符串；内容为空、过长或内部状态异常时返回 error。
func EncodeQRCodeSVG(content string) (string, error) {
	if content == "" {
		return "", fmt.Errorf("二维码内容不能为空")
	}
	q, err := encodeQRCode([]byte(content))
	if err != nil {
		return "", err
	}
	return q.svg(), nil
}

// encodeQRCode 构造完整二维码矩阵（含数据码字、纠错码、掩码选择与格式/版本信息）。
//
// 参数：data 为待编码字节。
// 返回值：二维码矩阵与错误。
func encodeQRCode(data []byte) (*qrCode, error) {
	version, err := chooseQRVersion(len(data))
	if err != nil {
		return nil, err
	}
	size := 17 + 4*version
	q := &qrCode{
		size:       size,
		version:    version,
		modules:    makeBoolMatrix(size),
		isFunction: makeBoolMatrix(size),
	}
	// 1) 写入模式指示符、字符计数与数据字节，并补齐到数据码字容量。
	dataCodewords := qrRawCodewords[version] - qrECPerBlockM[version]*qrBlocksM[version]
	bits := make([]bool, 0, dataCodewords*8)
	appendBits(&bits, 0x4, 4) // 字节模式 0100
	appendBits(&bits, len(data), 8)
	for _, b := range data {
		appendBits(&bits, int(b), 8)
	}
	if len(bits) > dataCodewords*8 {
		return nil, fmt.Errorf("二维码内容超出容量")
	}
	terminator := 4
	if rest := dataCodewords*8 - len(bits); rest < terminator {
		terminator = rest
	}
	appendBits(&bits, 0, terminator)
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	codewords := make([]byte, 0, dataCodewords)
	for i := 0; i < len(bits); i += 8 {
		v := 0
		for j := 0; j < 8; j++ {
			if bits[i+j] {
				v = v<<1 | 1
			} else {
				v <<= 1
			}
		}
		codewords = append(codewords, byte(v))
	}
	for pad := byte(0xEC); len(codewords) < dataCodewords; {
		codewords = append(codewords, pad)
		if pad == 0xEC {
			pad = 0x11
		} else {
			pad = 0xEC
		}
	}
	// 2) 分块计算 Reed-Solomon 纠错并经交错生成最终码字序列。
	allCodewords := q.interleave(codewords)
	// 3) 绘制功能图形、预留格式/版本信息区域。
	q.drawFunctionPatterns()
	// 4) 按蛇形顺序放置数据与纠错码字。
	q.drawCodewords(allCodewords)
	// 5) 在 8 种掩码中按标准惩罚分选择最优结果。
	bestMask := 0
	bestPenalty := int(^uint(0) >> 1)
	for mask := 0; mask < 8; mask++ {
		candidate := q.clone()
		candidate.applyMask(mask)
		candidate.drawFormatBits(mask)
		if p := candidate.penaltyScore(); p < bestPenalty {
			bestPenalty = p
			bestMask = mask
		}
	}
	q.mask = bestMask
	q.applyMask(bestMask)
	q.drawFormatBits(bestMask)
	return q, nil
}

// chooseQRVersion 根据数据字节长度选择满足 M 级纠错容量的最小版本。
//
// 参数：length 为数据字节长度。
// 返回值：版本号（1～8）或超长错误。
func chooseQRVersion(length int) (int, error) {
	for v := 1; v <= qrMaxVersion; v++ {
		dataCodewords := qrRawCodewords[v] - qrECPerBlockM[v]*qrBlocksM[v]
		if 4+8+length*8 <= dataCodewords*8 {
			return v, nil
		}
	}
	return 0, fmt.Errorf("二维码内容过长（最多约 152 字节）")
}

// makeBoolMatrix 创建 size×size 的二维布尔矩阵。
//
// 参数：size 为边长。
// 返回值：二维布尔矩阵。
func makeBoolMatrix(size int) [][]bool {
	m := make([][]bool, size)
	for i := range m {
		m[i] = make([]bool, size)
	}
	return m
}

// appendBits 将整数值的低 length 位按高位在前追加到比特序列。
//
// 参数：bits 为比特序列指针；value 为待追加值；length 为比特数。
// 返回值：无。
func appendBits(bits *[]bool, value, length int) {
	for i := length - 1; i >= 0; i-- {
		*bits = append(*bits, (value>>uint(i))&1 != 0)
	}
}

// clone 深拷贝当前矩阵与功能标记，用于比较不同掩码的惩罚分。
//
// 参数：无。
// 返回值：新的二维码副本。
func (q *qrCode) clone() *qrCode {
	cp := &qrCode{size: q.size, version: q.version, mask: q.mask}
	cp.modules = makeBoolMatrix(q.size)
	cp.isFunction = makeBoolMatrix(q.size)
	for y := 0; y < q.size; y++ {
		copy(cp.modules[y], q.modules[y])
		copy(cp.isFunction[y], q.isFunction[y])
	}
	return cp
}

// interleave 对数据码字分块计算纠错码，并按 QR 规范交错排列全部码字。
//
// 参数：data 为数据码字（长度等于版本的数据码字容量）。
// 返回值：交错后的完整码字序列。
func (q *qrCode) interleave(data []byte) []byte {
	version := q.version
	raw := qrRawCodewords[version]
	ecLen := qrECPerBlockM[version]
	numBlocks := qrBlocksM[version]
	numShortBlocks := numBlocks - raw%numBlocks
	shortBlockLen := raw / numBlocks
	shortDataLen := shortBlockLen - ecLen
	// 划分数据块（短块在前，长块在后）。
	dataBlocks := make([][]byte, numBlocks)
	ecBlocks := make([][]byte, numBlocks)
	offset := 0
	for b := 0; b < numBlocks; b++ {
		blockLen := shortDataLen
		if b >= numShortBlocks {
			blockLen++
		}
		block := append([]byte(nil), data[offset:offset+blockLen]...)
		offset += blockLen
		dataBlocks[b] = block
		ecBlocks[b] = reedSolomonRemainder(block, ecLen)
	}
	// 先交错数据码字（长块多出的一列先输出），再交错纠错码字。
	out := make([]byte, 0, raw)
	for i := 0; i <= shortDataLen; i++ {
		for b := 0; b < numBlocks; b++ {
			if i < len(dataBlocks[b]) {
				out = append(out, dataBlocks[b][i])
			}
		}
	}
	for i := 0; i < ecLen; i++ {
		for b := 0; b < numBlocks; b++ {
			out = append(out, ecBlocks[b][i])
		}
	}
	return out
}

// gfMultiply 在 GF(256)（本原多项式 0x11D）上计算乘法。
//
// 参数：x、y 为乘数。
// 返回值：乘积。
func gfMultiply(x, y byte) byte {
	var z byte
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x1D)
		if (y>>uint(i))&1 != 0 {
			z ^= x
		}
	}
	return z
}

// reedSolomonDivisor 计算生成多项式 (x-α^0)(x-α^1)…(x-α^(degree-1)) 的系数（不含最高次项 1）。
//
// 参数：degree 为纠错码字数。
// 返回值：系数切片（长度 degree，按 x 次数降序）。
func reedSolomonDivisor(degree int) []byte {
	result := make([]byte, degree)
	result[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			result[j] = gfMultiply(result[j], root)
			if j+1 < degree {
				result[j] ^= result[j+1]
			}
		}
		root = gfMultiply(root, 0x02)
	}
	return result
}

// reedSolomonRemainder 计算数据多项式的 Reed-Solomon 纠错码字。
//
// 参数：data 为数据码字；degree 为纠错码字数。
// 返回值：长度 degree 的纠错码字。
func reedSolomonRemainder(data []byte, degree int) []byte {
	divisor := reedSolomonDivisor(degree)
	result := make([]byte, degree)
	for _, b := range data {
		factor := b ^ result[0]
		copy(result, result[1:])
		result[degree-1] = 0
		for i := 0; i < degree; i++ {
			result[i] ^= gfMultiply(divisor[i], factor)
		}
	}
	return result
}

// setFunction 设置功能模块的颜色并标记为功能区域。
//
// 参数：x、y 为坐标（x 为列、y 为行）；dark 表示是否深色。
// 返回值：无。
func (q *qrCode) setFunction(x, y int, dark bool) {
	if x < 0 || y < 0 || x >= q.size || y >= q.size {
		return
	}
	q.modules[y][x] = dark
	q.isFunction[y][x] = true
}

// drawFinderPattern 以指定中心绘制 7×7 定位图形及外侧白色分隔带。
//
// 参数：cx、cy 为定位图形中心坐标。
// 返回值：无。
func (q *qrCode) drawFinderPattern(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			dist := absInt(dx)
			if absInt(dy) > dist {
				dist = absInt(dy)
			}
			xx, yy := cx+dx, cy+dy
			if xx >= 0 && yy >= 0 && xx < q.size && yy < q.size {
				q.setFunction(xx, yy, dist != 2 && dist != 4)
			}
		}
	}
}

// drawAlignmentPattern 以指定中心绘制 5×5 校正图形。
//
// 参数：cx、cy 为中心坐标。
// 返回值：无。
func (q *qrCode) drawAlignmentPattern(cx, cy int) {
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			dist := absInt(dx)
			if absInt(dy) > dist {
				dist = absInt(dy)
			}
			q.setFunction(cx+dx, cy+dy, dist != 1)
		}
	}
}

// drawFunctionPatterns 绘制定时图形、定位图形、校正图形、暗模块并预留格式/版本信息区域。
//
// 参数：无。
// 返回值：无。
func (q *qrCode) drawFunctionPatterns() {
	size := q.size
	// 定时图形：第 6 行 / 第 6 列黑白交替。
	for i := 0; i < size; i++ {
		q.setFunction(6, i, i%2 == 0)
		q.setFunction(i, 6, i%2 == 0)
	}
	// 三个定位图形（含分隔带）。
	q.drawFinderPattern(3, 3)
	q.drawFinderPattern(size-4, 3)
	q.drawFinderPattern(3, size-4)
	// 校正图形（跳过与三个定位图形重叠的角部位置）。
	centers := qrAlignCenters[q.version]
	n := len(centers)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue
			}
			q.drawAlignmentPattern(centers[i], centers[j])
		}
	}
	// 先以掩码 0 占位写入格式信息，确保对应模块标记为功能区域。
	q.drawFormatBits(0)
	q.drawVersion()
}

// drawFormatBits 写入 15 位格式信息（纠错等级 M + 掩码编号）并绘制固定的暗模块。
//
// 参数：mask 为掩码编号（0～7）。
// 返回值：无。
func (q *qrCode) drawFormatBits(mask int) {
	// 纠错等级 M 的编码为 00。
	data := mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	size := q.size
	// 第一份格式信息：左上角定位图形周围。
	for i := 0; i <= 5; i++ {
		q.setFunction(8, i, (bits>>uint(i))&1 != 0)
	}
	q.setFunction(8, 7, (bits>>6)&1 != 0)
	q.setFunction(8, 8, (bits>>7)&1 != 0)
	q.setFunction(7, 8, (bits>>8)&1 != 0)
	for i := 9; i < 15; i++ {
		q.setFunction(14-i, 8, (bits>>uint(i))&1 != 0)
	}
	// 第二份格式信息：右上角与左下角。
	for i := 0; i < 8; i++ {
		q.setFunction(size-1-i, 8, (bits>>uint(i))&1 != 0)
	}
	for i := 8; i < 15; i++ {
		q.setFunction(8, size-15+i, (bits>>uint(i))&1 != 0)
	}
	// 固定暗模块。
	q.setFunction(8, size-8, true)
}

// drawVersion 在版本 ≥7 时写入 18 位版本信息（BCH(18,6) 校验）。
//
// 参数：无。
// 返回值：无。
func (q *qrCode) drawVersion() {
	if q.version < 7 {
		return
	}
	rem := q.version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	bits := q.version<<12 | rem
	for i := 0; i < 18; i++ {
		bit := (bits>>uint(i))&1 != 0
		a := q.size - 11 + i%3
		b := i / 3
		q.setFunction(a, b, bit)
		q.setFunction(b, a, bit)
	}
}

// drawCodewords 按从右下角开始的双列蛇形顺序把交错码字写入非功能模块。
//
// 参数：codewords 为交错后的数据与纠错码字。
// 返回值：无。
func (q *qrCode) drawCodewords(codewords []byte) {
	size := q.size
	bitIndex := 0
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				upward := ((right + 1) & 2) == 0
				y := vert
				if upward {
					y = size - 1 - vert
				}
				if !q.isFunction[y][x] && bitIndex < len(codewords)*8 {
					q.modules[y][x] = (codewords[bitIndex>>3]>>uint(7-(bitIndex&7)))&1 != 0
					bitIndex++
				}
			}
		}
	}
}

// applyMask 对非功能模块应用指定掩码规则（异或翻转）。
//
// 参数：mask 为掩码编号（0～7）。
// 返回值：无。
func (q *qrCode) applyMask(mask int) {
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if q.isFunction[y][x] {
				continue
			}
			invert := false
			switch mask {
			case 0:
				invert = (x+y)%2 == 0
			case 1:
				invert = y%2 == 0
			case 2:
				invert = x%3 == 0
			case 3:
				invert = (x+y)%3 == 0
			case 4:
				invert = (x/3+y/2)%2 == 0
			case 5:
				invert = x*y%2+x*y%3 == 0
			case 6:
				invert = (x*y%2+x*y%3)%2 == 0
			case 7:
				invert = ((x+y)%2+x*y%3)%2 == 0
			}
			if invert {
				q.modules[y][x] = !q.modules[y][x]
			}
		}
	}
}

// penaltyScore 按 QR 标准四条规则计算矩阵惩罚分（分数越低越易识别）。
//
// 参数：无。
// 返回值：惩罚总分。
func (q *qrCode) penaltyScore() int {
	size := q.size
	score := 0
	// 规则 1：行与列中连续同色模块 ≥5 的惩罚。
	for y := 0; y < size; y++ {
		runColor := q.modules[y][0]
		runLen := 1
		for x := 1; x < size; x++ {
			if q.modules[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + runLen - 5
				}
				runColor = q.modules[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + runLen - 5
		}
	}
	for x := 0; x < size; x++ {
		runColor := q.modules[0][x]
		runLen := 1
		for y := 1; y < size; y++ {
			if q.modules[y][x] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + runLen - 5
				}
				runColor = q.modules[y][x]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + runLen - 5
		}
	}
	// 规则 2：2×2 同色块惩罚。
	for y := 0; y+1 < size; y++ {
		for x := 0; x+1 < size; x++ {
			c := q.modules[y][x]
			if c == q.modules[y][x+1] && c == q.modules[y+1][x] && c == q.modules[y+1][x+1] {
				score += 3
			}
		}
	}
	// 规则 3：出现 1:1:3:1:1 类似定位图形且一侧有 4 个浅色模块的模式。
	patternA := []bool{true, false, true, true, true, false, true, false, false, false, false}
	patternB := []bool{false, false, false, false, true, false, true, true, true, false, true}
	for y := 0; y < size; y++ {
		row := q.modules[y]
		for x := 0; x+11 <= size; x++ {
			if matchPattern(row[x:x+11], patternA) || matchPattern(row[x:x+11], patternB) {
				score += 40
			}
		}
	}
	for x := 0; x < size; x++ {
		col := make([]bool, size)
		for y := 0; y < size; y++ {
			col[y] = q.modules[y][x]
		}
		for y := 0; y+11 <= size; y++ {
			if matchPattern(col[y:y+11], patternA) || matchPattern(col[y:y+11], patternB) {
				score += 40
			}
		}
	}
	// 规则 4：暗模块比例偏离 50% 的惩罚。
	dark := 0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if q.modules[y][x] {
				dark++
			}
		}
	}
	total := size * size
	k := (absInt(dark*20-total*10) + total - 1) / total
	score += k * 10
	return score
}

// matchPattern 判断等长布尔切片内容是否与模式一致。
//
// 参数：target 为待检查切片；pattern 为模式切片。
// 返回值：完全一致返回 true。
func matchPattern(target, pattern []bool) bool {
	if len(target) != len(pattern) {
		return false
	}
	for i := range pattern {
		if target[i] != pattern[i] {
			return false
		}
	}
	return true
}

// absInt 返回整数绝对值。
//
// 参数：v 为整数。
// 返回值：绝对值。
func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// svg 将二维码矩阵渲染为带 4 模块静区的紧凑 SVG（每行连续深色模块合并为一条横向矩形）。
//
// 参数：无。
// 返回值：SVG 字符串。
func (q *qrCode) svg() string {
	const quiet = 4
	dim := q.size + quiet*2
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="100%%" height="100%%" role="img" aria-label="两步验证二维码" shape-rendering="crispEdges">`, dim, dim)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/><path fill="#000000" d="`, dim, dim)
	for y := 0; y < q.size; y++ {
		x := 0
		for x < q.size {
			if !q.modules[y][x] {
				x++
				continue
			}
			start := x
			for x < q.size && q.modules[y][x] {
				x++
			}
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", start+quiet, y+quiet, x-start, x-start)
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}
