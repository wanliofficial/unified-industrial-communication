package custom

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// 本文件是「抓包 → 配置」的推断器。
//
// # 它为什么存在
//
// `custom` 驱动最难的一步不是写模板，而是配那组定界参数：responseSkip 是几、
// 数据后面还有没有 CRC、长度字段在哪。这些值只能从抓包里读出来，而肉眼比对
// 十几帧十六进制很容易看错一位——看错的表现是「数据整体错位但仍然是合法
// 数值」，最难查。
//
// # 它的立场：只报「在全部样本上都成立」的结论
//
// 每一条 Finding 都是一个**可以逐字节复核的不变式**，不是猜测：
//
//   - 长度字段：存在 offset/width/endian/bias 使得**每一帧**都满足
//     `字段值 + bias == 帧长`（或 == 帧长 - responseSkip，见 bias 说明）。
//   - 校验：存在算法与覆盖范围使得**每一帧**的尾部都等于该算法算出的值。
//   - 公共前缀：所有样本逐字节相同的最长开头。
//
// 推断不出来时返回空结果并说明**缺什么**（例如「只给了 1 帧」或「所有帧等长」），
// 而不是给一个「大概是 4」的答案。一份看起来专业但错一位的配置，比没有配置
// 更贵：它会让现场的人在错误的方向上找一整天。

// Frame 是一条抓包样本。
type Frame struct {
	// Name 用于在结果里指代这一帧，例如 "读应答 #2"。
	Name string
	Raw  []byte
}

// Finding 是一条在全部样本上都成立的结论。
type Finding struct {
	// Kind 是 "length" / "checksum" / "prefix" 之一。
	Kind string
	// Summary 是一句话结论。
	Summary string
	// Labels 是可直接粘进设备配置的值；为空表示这条结论不能直接转成配置。
	Labels map[string]string
	// Note 是这条结论的适用条件与不能推出的东西。
	Note string
}

// Infer 在样本上找所有成立的不变式。
//
// 传入的样本应当是**同一方向**的帧：全是应答，或全是请求。混着传会让公共
// 前缀退化成 1 字节，长度字段也几乎必然找不到——这不是推断失败，是输入不对。
func Infer(frames []Frame) []Finding {
	frames = normalizeFrames(frames)
	if len(frames) == 0 {
		return []Finding{{
			Kind:    "prefix",
			Summary: "没有可用样本",
			Note:    "至少需要 1 帧才能谈公共前缀，至少 2 帧（且长度不同）才能推断长度字段。",
		}}
	}

	var out []Finding
	out = append(out, inferPrefix(frames)...)
	out = append(out, inferLength(frames)...)
	out = append(out, inferChecksum(frames)...)
	if len(out) == 0 {
		out = append(out, Finding{
			Kind:    "prefix",
			Summary: "没有找到任何在全部样本上都成立的不变式",
			Note: "常见原因：样本来自不同设备/不同命令、样本太少（长度字段至少需要 2 帧且长度不同）、" +
				"或者协议本身没有固定结构。此时只能用 customread -raw 逐帧比对。",
		})
	}
	return out
}

// normalizeFrames 丢掉空帧，保留顺序。
func normalizeFrames(in []Frame) []Frame {
	out := make([]Frame, 0, len(in))
	for i, f := range in {
		if len(f.Raw) == 0 {
			continue
		}
		if strings.TrimSpace(f.Name) == "" {
			f.Name = fmt.Sprintf("#%d", i+1)
		}
		out = append(out, f)
	}
	return out
}

// inferPrefix 报出所有样本的最长公共前缀。
//
// 这条结论不能直接当 responseSkip 用：公共前缀通常覆盖「同步字 + 命令 + 地址」
// 这些**请求里也有**的字段，而数据区之后可能还有校验。它给出的信息是
// 「头部至少这么长」，用来缩小人工比对的区间。
func inferPrefix(frames []Frame) []Finding {
	limit := len(frames[0].Raw)
	for _, f := range frames[1:] {
		if len(f.Raw) < limit {
			limit = len(f.Raw)
		}
	}
	n := 0
	for n < limit {
		b := frames[0].Raw[n]
		same := true
		for _, f := range frames[1:] {
			if f.Raw[n] != b {
				same = false
				break
			}
		}
		if !same {
			break
		}
		n++
	}
	if n == 0 {
		return nil
	}
	return []Finding{{
		Kind:    "prefix",
		Summary: fmt.Sprintf("全部 %d 帧的公共前缀是 %d 字节：% x", len(frames), n, frames[0].Raw[:n]),
		Note: "这只是「头部至少这么长」，**不等于** responseSkip：数据区之后可能还有校验，" +
			"而 responseSkip 是「数据之前的字节数」。用 -raw 比对一条已知点位后再定。",
	}}
}

// inferLength 找长度字段。
//
// 判据：存在 (offset, width, endian, bias) 使得**每一帧**都满足
// `字段值 + bias == 帧长`。
//
// 为什么要 bias：长度字段数的可能是整帧长度、也可能是数据字节数。前者
// bias = -responseSkip，后者 bias = 0 或 +尾部长度。把 bias 作为未知量一起
// 解出来，就不必先猜「这个字段到底在数什么」。
//
// 为什么至少要两帧不同长度：如果所有帧等长，那么**任何一个常量字段**都能
// 配上某个 bias 满足等式——那是纯粹的重言式，报出来只会误导人。
func inferLength(frames []Frame) []Finding {
	if len(frames) < 2 {
		return nil
	}
	lengths := map[int]struct{}{}
	for _, f := range frames {
		lengths[len(f.Raw)] = struct{}{}
	}
	if len(lengths) < 2 {
		return []Finding{{
			Kind:    "length",
			Summary: fmt.Sprintf("全部 %d 帧等长（%d 字节），无法推断长度字段", len(frames), len(frames[0].Raw)),
			Note: "所有帧等长时，任何常量字段都能配上某个 bias 满足「字段值 + bias == 帧长」，" +
				"那是重言式而不是证据。请补几条**长度不同**的应答（例如读 1 个字和读 8 个字）。",
		}}
	}

	minLen := len(frames[0].Raw)
	for _, f := range frames[1:] {
		if len(f.Raw) < minLen {
			minLen = len(f.Raw)
		}
	}

	type cand struct {
		offset, width int
		order         binary.ByteOrder
		bias          int
	}
	seen := map[string]cand{}
	for offset := 0; offset < minLen; offset++ {
		for _, width := range []int{1, 2, 4} {
			if offset+width > minLen {
				continue
			}
			for _, order := range []binary.ByteOrder{binary.BigEndian, binary.LittleEndian} {
				if width == 1 && order == binary.LittleEndian {
					continue // 1 字节没有字节序之分，避免重复报
				}
				ok := true
				bias := 0
				for i, f := range frames {
					v := readUint(f.Raw[offset:offset+width], order)
					b := len(f.Raw) - v
					if i == 0 {
						bias = b
						continue
					}
					if b != bias {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				// bias 的物理含义是「帧长与长度值之间差的那点头部+尾部字节数」，
				// 所以它必然是个小数。一个 -16777209 这样的解虽然满足等式
				// （4 字节字段把同步字和命令都当成了数值高位），但它描述的
				// 「长度」在物理上不存在，报出来只会把人引到一个错误的偏移。
				// 上界取 64 已经很宽松：私有设备的帧头加尾部远小于这个数。
				if bias < 0 || bias > maxFramingBias {
					continue
				}
				// bias 的物理含义是「帧长与长度值之间差的那点头部+尾部字节数」，
				// 所以它必然是个小数。一个 -16777209 这样的解虽然满足等式
				// （4 字节字段把同步字和命令都当成了数值高位），但它描述的
				// 「长度」在物理上不存在，报出来只会把人引到一个错误的偏移。
				// 这里给一个宽松的上界：私有协议的头部+尾部远小于 64 字节。
				if bias < 0 || bias > maxFramingBias {
					continue
				}
				// 全零字段配出来的 bias 等于帧长，是最没有信息量的一种：
				// 它只是「帧长等于帧长」。丢掉。
				allZero := true
				for _, f := range frames {
					if readUint(f.Raw[offset:offset+width], order) != 0 {
						allZero = false
						break
					}
				}
				if allZero {
					continue
				}
				key := fmt.Sprintf("%d/%d/%v/%d", offset, width, order, bias)
				seen[key] = cand{offset: offset, width: width, order: order, bias: bias}
			}
		}
	}
	if len(seen) == 0 {
		return []Finding{{
			Kind:    "length",
			Summary: "没有找到满足「字段值 + bias == 帧长」的字段",
			Note: "可能这份协议不带长度字段（定长应答），也可能长度字段数的是别的量" +
				"（例如只数数据字节而不含头尾，那仍然满足本判据，只是 bias 不同）。" +
				"如果所有样本长度都不同但确实找不到，检查一下是不是把请求和应答混着传了。",
		}}
	}

	list := make([]cand, 0, len(seen))
	for _, c := range seen {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].offset != list[j].offset {
			return list[i].offset < list[j].offset
		}
		if list[i].width != list[j].width {
			return list[i].width < list[j].width
		}
		return list[i].bias < list[j].bias
	})

	// 多个候选都成立时要说清楚：长度值小于 256 时，1 字节宽度的「低位」
	// 一定也跟着成立；同理 2 字节的「低 16 位」在大长度下也成立。这不是推断
	// 失败，是数据本身不足以区分——把候选全列出来，并指出优先试哪个。
	ambiguous := ""
	if len(list) > 1 {
		ambiguous = fmt.Sprintf("（共 %d 个候选都成立：窄字段通常是宽字段的高位或低位，优先试宽度大的那个；"+
			"若宽的那个读出来是 0 或明显过大，再退到窄的）", len(list))
	}

	out := make([]Finding, 0, len(list))
	for _, c := range list {
		endian := "be"
		if c.order == binary.LittleEndian {
			endian = "le"
		}
		out = append(out, Finding{
			Kind: "length",
			Summary: fmt.Sprintf("偏移 %d 起 %d 字节（%s）与帧长同步变化：长度值 = 帧长 - %d，全部 %d 帧成立%s",
				c.offset, c.width, endian, c.bias, len(frames), ambiguous),
			// 刻意**不**给 responseLengthBias：推断解的是「长度值 + N == 帧长」，
			// 而配置里的 responseLengthBias 解的是「头部之后要读多少」，
			// 两者差一个 responseSkip，而 responseSkip 无法从样本推断。
			// 直接给出一个语义不同的数字，比不给更贵——现场会照着粘。
			Labels: map[string]string{
				"responseLengthAt":     fmt.Sprint(c.offset),
				"responseLengthWidth":  fmt.Sprint(c.width),
				"responseLengthEndian": endian,
			},
			Note: fmt.Sprintf("配置里「头部之后要读的字节数」= 长度值 + responseLengthBias，"+
				"所以 responseLengthBias = %d - responseSkip。"+
				"例如头部 4 字节则填 %d；若长度字段数的恰好就是数据字节数，则填尾部字节数（尾部 2 字节 CRC 时填 2）。"+
				"responseSkip 只能由你从抓包确定，本工具不猜。", c.bias, c.bias-4),
		})
	}
	return out
}

// inferChecksum 找尾部校验。
//
// 判据：存在算法与覆盖范围，使得**每一帧**尾部若干字节都等于该算法算出的值。
//
// 这是唯一能给出「确定性结论」的一类推断：CRC 是纯函数，验过就是验过。
func inferChecksum(frames []Frame) []Finding {
	type algo struct {
		name string
		fn   func([]byte) uint16
	}
	algos := []algo{
		{"CRC-16/MODBUS", CRC16Modbus},
		{"CRC-16/X-25", crc16X25},
	}

	minLen := len(frames[0].Raw)
	for _, f := range frames[1:] {
		if len(f.Raw) < minLen {
			minLen = len(f.Raw)
		}
	}

	var out []Finding
	for _, a := range algos {
		for tail := 2; tail <= 4 && tail <= minLen; tail++ {
			// 校验值按小端还是大端摆在尾部，两种都试——私有协议两种都见过。
			for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
				ok := true
				for _, f := range frames {
					body := f.Raw[:len(f.Raw)-tail]
					got := readUint(f.Raw[len(f.Raw)-tail:], order)
					if uint16(got) != a.fn(body) {
						ok = false
						break
					}
				}
				if !ok {
					continue
				}
				endian := "le"
				if order == binary.BigEndian {
					endian = "be"
				}
				out = append(out, Finding{
					Kind: "checksum",
					Summary: fmt.Sprintf("尾部 %d 字节是 %s（%s），覆盖前 %d 字节，全部 %d 帧成立",
						tail, a.name, endian, len(frames[0].Raw)-tail, len(frames)),
					Labels: map[string]string{
						"responseTrailer": fmt.Sprint(tail),
					},
					Note: "驱动**不校验**应答校验和（私有设备的校验规则千差万别，猜错会把好数据判坏）。" +
						"这条结论的用途是确定 responseTrailer——少读这 " + fmt.Sprint(tail) +
						" 字节会让之后每次读都整体错位。",
				})
			}
		}
	}
	return out
}

// maxFramingBias 是「帧长 - 长度值」的合理上界。
//
// 它代表头部与尾部的字节数之和。私有设备的帧头通常几个字节到十几个字节，
// 取 64 已经很宽松；超过它的解几乎都是把相邻字段当成数值高位拼出来的，
// 等式成立但物理上不成立。
const maxFramingBias = 64

// readUint 按宽度与字节序解出无符号整数。
func readUint(b []byte, order binary.ByteOrder) int {
	switch len(b) {
	case 1:
		return int(b[0])
	case 2:
		return int(order.Uint16(b))
	case 4:
		v := order.Uint32(b)
		if v > 0x7FFFFFFF {
			return -1
		}
		return int(v)
	}
	return -1
}

// crc16X25 是 CRC-16/X-25：反转多项式 0x8408、初值 0xFFFF、结果取反。
//
// 它是 DL/T 698.45、IEC 60870-5 等电力规约的常用校验，与 MODBUS 的差别只在
// 多项式与最终异或——现场两种都遇到过，所以两个都试。
func crc16X25(b []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, x := range b {
		crc ^= uint16(x)
		for i := 0; i < 8; i++ {
			if crc&1 != 0 {
				crc = (crc >> 1) ^ 0x8408
			} else {
				crc >>= 1
			}
		}
	}
	return crc ^ 0xFFFF
}
