package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"uic/internal/enipacd"
)

// uic enip-acd 离线解析 RSLogix 5000 的 .acd 工程归档，还原标签清单。
//
// ⚠️ 来源分级 D/C：归档布局依据文章描述，仓库内无一手的 .acd 样本或厂商
// 规范，采用启发式扫描，未经真机/真实工程文件验证。结果仅供参考，现场以
// RSLogix/Studio 5000 为准；本命令不冒充已验证、不标 ✅。
func enipacdCmd(args []string) {
	fs := flag.NewFlagSet("enip-acd", flag.ExitOnError)
	file := fs.String("file", "", ".acd 工程归档路径（必填）")
	listFiles := fs.Bool("list", false, "只列出归档内的成员文件，不解析符号")
	fs.Parse(args)
	if *file == "" {
		fmt.Fprintln(os.Stderr, "-file 必填")
		os.Exit(2)
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取归档失败: %v\n", err)
		os.Exit(1)
	}
	arc, err := enipacd.Parse(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析归档失败: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if *listFiles {
		type listed struct {
			Name string `json:"name"`
			Size int    `json:"size"`
		}
		out := make([]listed, 0, len(arc.Files))
		for _, f := range arc.Files {
			out = append(out, listed{Name: f.Name, Size: len(f.Data)})
		}
		_ = enc.Encode(out)
		return
	}
	syms, err := arc.Symbols()
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析符号树失败: %v\n", err)
		os.Exit(1)
	}
	_ = enc.Encode(syms)
}
