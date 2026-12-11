// Package enipacd 解析 Rockwell RSLogix 5000 的 .acd 工程归档，离线还原
// 控制器/程序标签树。
//
// 来源分级：D/C 档。归档布局依据文章描述（[文本头][文件数据区，逐文件可
// gzip][尾部文件表，每项 528 字节 = 520 字节 UTF-16 名 + 4 长度 + 4 偏移]），
// 仓库内无一手 .acd 样本、无厂商规范，采用启发式扫描尾部文件表，未经真机
// 或真实工程文件验证。结果仅供参考，现场以 RSLogix/Studio 5000 为准。
// 不冒充已验证，不标 ✅。
package enipacd

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

const (
	entrySize     = 528
	nameBytes     = 520
	headerTailMin = entrySize
)

var (
	// ErrNotACD 表示输入不像 .acd 归档（文件表无法解析）。
	ErrNotACD = errors.New("enipacd: not a recognizable .acd archive")
	// ErrFileNotFound 表示归档里没有请求的文件。
	ErrFileNotFound = errors.New("enipacd: file not found in archive")
)

// Archive 是一份已解析的 .acd 归档。
type Archive struct {
	Files []ArchiveFile
}

// ArchiveFile 是归档里的一个成员文件（已解压）。
type ArchiveFile struct {
	Name string
	Data []byte
}

// utf16leToString 把 UTF-16LE 字节解码为字符串，去掉尾部 NUL。
func utf16leToString(b []byte) string {
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(b[i:i+2]))
	}
	s := string(utf16.Decode(units))
	return strings.TrimRight(s, "\x00")
}

// Parse 解析 .acd 归档。它从文件末尾按 528 字节步进扫描文件表项：
// 每项的 UTF-16 名必须是可打印的、长度与偏移必须落在文件内；一旦某项不合
// 法则停止。这种启发式在无一手规范时可行，但可能漏项或误判——故标 C 档。
func Parse(data []byte) (*Archive, error) {
	if len(data) < headerTailMin {
		return nil, ErrNotACD
	}
	a := &Archive{}
	// 从末尾倒着扫描文件表项。
	for off := len(data) - entrySize; off >= 0; off -= entrySize {
		entry := data[off : off+entrySize]
		name := utf16leToString(entry[:nameBytes])
		length := binary.LittleEndian.Uint32(entry[nameBytes : nameBytes+4])
		pos := binary.LittleEndian.Uint32(entry[nameBytes+4 : nameBytes+8])
		if !validName(name) || length == 0 || uint64(pos)+uint64(length) > uint64(len(data)) {
			// 文件表项从某处开始；遇到非法项即停止（表在末尾连续）。
			if len(a.Files) == 0 {
				continue
			}
			break
		}
		raw := data[pos : pos+length]
		content, err := maybeGunzip(raw)
		if err != nil {
			// 单个成员解压失败：跳过该成员而不是让整份归档解析失败。
			continue
		}
		a.Files = append(a.Files, ArchiveFile{Name: name, Data: content})
	}
	if len(a.Files) == 0 {
		return nil, ErrNotACD
	}
	// 表是从末尾往前扫的，反转成归档内自然顺序。
	for i, j := 0, len(a.Files)-1; i < j; i, j = i+1, j-1 {
		a.Files[i], a.Files[j] = a.Files[j], a.Files[i]
	}
	return a, nil
}

func validName(s string) bool {
	if s == "" || len(s) > 260 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0xFFFD {
			return false
		}
	}
	return true
}

// maybeGunzip 尝试 gzip 解压；不是 gzip 流则原样返回。
func maybeGunzip(b []byte) ([]byte, error) {
	if len(b) < 2 || b[0] != 0x1F || b[1] != 0x8B {
		return b, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// File 返回指定名字的成员文件（大小写不敏感）。
func (a *Archive) File(name string) ([]byte, error) {
	for _, f := range a.Files {
		if strings.EqualFold(f.Name, name) {
			return f.Data, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrFileNotFound, name)
}
