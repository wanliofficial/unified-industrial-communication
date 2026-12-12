package enipacd

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

// Symbol 是 .acd 离线解析出的一个标签/符号（C 档，字段尽力而为）。
type Symbol struct {
	Name           string `json:"name"`
	Type           string `json:"type,omitempty"`
	Dimensions     string `json:"dimensions,omitempty"`
	ExternalAccess string `json:"externalAccess,omitempty"`
	Scope          string `json:"scope,omitempty"` // controller / program:<name>
}

// utf16ToUTF8 把 UTF-16（含或不含 BOM）转成 UTF-8。TagInfo.XML 在 .acd 里
// 通常是 UTF-16LE，encoding/xml 不接受 UTF-16 输入，故先转换。
func utf16ToUTF8(b []byte) []byte {
	le := true
	if len(b) >= 2 {
		if b[0] == 0xFE && b[1] == 0xFF {
			le = false
			b = b[2:]
		} else if b[0] == 0xFF && b[1] == 0xFE {
			b = b[2:]
		}
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		var u uint16
		if le {
			u = binary.LittleEndian.Uint16(b[i : i+2])
		} else {
			u = binary.BigEndian.Uint16(b[i : i+2])
		}
		units = append(units, u)
	}
	return []byte(string(utf16.Decode(units)))
}

// ParseTagInfo 从 TagInfo.XML（UTF-16 或 UTF-8）里提取符号清单。
// 用 token 流而非结构绑定，容忍未知的 RSLogix schema 版本：凡元素本地名
// 以 "Tag" 结尾（Tag/TagDef/...）且带 Name/Name 类属性者收一条。
func ParseTagInfo(data []byte) ([]Symbol, error) {
	raw := data
	if looksUTF16(data) {
		raw = utf16ToUTF8(data)
	}
	// encoding/xml 不接受 UTF-16 声明（即便字节已转 UTF-8），把声明规范化为
	// utf-8，避免 CharsetReader 报错。
	raw = bytes.ReplaceAll(raw, []byte(`encoding="utf-16"`), []byte(`encoding="utf-8"`))
	raw = bytes.ReplaceAll(raw, []byte(`encoding='utf-16'`), []byte(`encoding='utf-8'`))
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var out []Symbol
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("enipacd: malformed TagInfo.XML: %w", err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		local := start.Name.Local
		if !strings.HasSuffix(local, "Tag") && !strings.HasSuffix(local, "TagDef") {
			continue
		}
		attrs := map[string]string{}
		for _, a := range start.Attr {
			attrs[strings.ToLower(a.Name.Local)] = a.Value
		}
		name := firstNonEmpty(attrs["name"], attrs["tagname"])
		if name == "" {
			continue
		}
		sym := Symbol{
			Name:           name,
			Type:           firstNonEmpty(attrs["type"], attrs["datatype"]),
			Dimensions:     firstNonEmpty(attrs["dimensions"], attrs["dimension"]),
			ExternalAccess: firstNonEmpty(attrs["externalaccess"], attrs["access"]),
		}
		out = append(out, sym)
	}
	return out, nil
}

func looksUTF16(b []byte) bool {
	if len(b) >= 2 && ((b[0] == 0xFF && b[1] == 0xFE) || (b[0] == 0xFE && b[1] == 0xFF)) {
		return true
	}
	// 无 BOM 时：奇数个 NUL 字节是 UTF-16LE 的强信号。
	nul := 0
	for i, c := range b {
		if c == 0 && i%2 == 1 {
			nul++
		}
	}
	return nul > 2
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Symbols 是 Archive 的便捷方法：定位 TagInfo.XML 并解析符号树。
func (a *Archive) Symbols() ([]Symbol, error) {
	data, err := a.File("TagInfo.XML")
	if err != nil {
		return nil, err
	}
	return ParseTagInfo(data)
}
