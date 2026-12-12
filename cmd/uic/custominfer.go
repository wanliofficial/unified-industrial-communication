package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strings"

	customcodec "uic/internal/codec/custom"
)

// uic custominfer 从一段抓包里推断 custom 驱动的定界配置。
//
// 它解决的是这类驱动的**第一个小时**：手上有一台私有设备、一份抓包，
// 但不知道应答哪里是头、有没有校验、长度字段在不在。这一步现在只能靠肉眼
// 比对十六进制，而看错一位的后果是「数据整体错位但仍然是合法数值」——最难查
// 的一类错误。
//
// 立场：只报**在全部样本上都成立**的不变式，不报「大概是 4」。
// 推断不出来时说明缺什么，让人知道该去补哪种样本。
//
// 用法：
//
//	uic custominfer -frame 'aa 01 00 02 12 34 45 db' -frame 'aa 01 00 04 ...'
//	uic custominfer -file captures.txt          # 一行一帧，# 开头是注释
//	cat captures.txt | uic custominfer -file -  # 从标准输入读
//
// 边界：只做推断，不连设备、不发报文。要验证推断出来的配置，用 customread。
func custominferCmd(args []string) {
	fs := flag.NewFlagSet("custominfer", flag.ExitOnError)
	var frames multiFlag
	fs.Var(&frames, "frame", "一帧十六进制（可重复；空格/逗号/0x/短横线都接受）")
	file := fs.String("file", "", "从文件读，一行一帧；- 表示标准输入")
	fs.Parse(args)

	var all []customcodec.Frame
	for _, f := range frames {
		b, err := customcodec.ParseHex(f)
		if err != nil {
			fmt.Fprintf(os.Stderr, "-frame 解析失败: %v\n", err)
			os.Exit(2)
		}
		all = append(all, customcodec.Frame{Name: fmt.Sprintf("frame#%d", len(all)+1), Raw: b})
	}

	if *file != "" {
		lines, err := readFrameLines(*file)
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取 %s 失败: %v\n", *file, err)
			os.Exit(1)
		}
		for _, ln := range lines {
			b, err := customcodec.ParseHex(ln.text)
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s:%d 解析失败: %v\n", ln.src, ln.line, err)
				os.Exit(2)
			}
			all = append(all, customcodec.Frame{Name: fmt.Sprintf("%s:%d", ln.src, ln.line), Raw: b})
		}
	}

	if len(all) == 0 {
		fmt.Fprintln(os.Stderr, "至少给一帧：-frame 'aa 01 ...' 或 -file captures.txt")
		os.Exit(2)
	}

	fmt.Printf("样本 %d 帧", len(all))
	lengths := map[int]struct{}{}
	for _, f := range all {
		lengths[len(f.Raw)] = struct{}{}
	}
	fmt.Printf("，长度分布 %d 种\n\n", len(lengths))

	fmt.Print(customcodec.FormatFindings(customcodec.Infer(all)))

	fmt.Println()
	fmt.Println("下一步：把上面的 labels 填进设备配置，再用 customread 对着一条已知点位验证——")
	fmt.Println("推断只保证「在给的这几帧上成立」，不保证这就是设备的全部形态。")
}

// frameLine 是文件里的一行样本。
type frameLine struct {
	src  string
	line int
	text string
}

// readFrameLines 读「一行一帧」的文件。空行与 # 开头的行跳过。
func readFrameLines(path string) ([]frameLine, error) {
	var (
		in   *os.File
		name = path
		err  error
	)
	if path == "-" {
		in = os.Stdin
		name = "<stdin>"
	} else {
		in, err = os.Open(path)
		if err != nil {
			return nil, err
		}
		defer in.Close()
	}
	var out []frameLine
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		out = append(out, frameLine{src: name, line: n, text: text})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// multiFlag 收集可重复出现的字符串参数。
type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, " | ") }

func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}
