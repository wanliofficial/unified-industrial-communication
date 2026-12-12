package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"uic/internal/driver"
	httpdrv "uic/internal/driver/http"
	"uic/internal/model"
)

// uic httpread 是 HTTP 轮询驱动的自检命令。
//
// 它要回答的问题与工业协议的自检不同：对端不是 PLC，而是一个 Web 接口，
// 所以「连不通」通常不是网络问题，而是路径、认证头或应答格式不对。因此
// 这条命令把这三件事拆开验：-raw 只看对方回了什么，默认模式再看取值路径
// 是否对得上。
//
// 边界：只做单次请求，不做轮询、不跟随 OAuth 之类的多步认证。
func httpreadCmd(args []string) {
	fs := flag.NewFlagSet("httpread", flag.ExitOnError)
	addr := fs.String("addr", "http://127.0.0.1:8080", "基地址 host:port 或 http(s)://host[:port]")
	path := fs.String("path", "", "请求路径，如 /api/v1/status")
	format := fs.String("format", "json", "应答格式：json / form / text")
	fields := fs.String("field", "", "取值路径，逗号分隔；json 用点路径，form 用键名，text 留空")
	typ := fs.String("type", "float64", "数据类型：float64/float32/int16/uint16/int32/uint32/bool/string")
	headers := fs.String("headers", "", "请求头，每行一个 `名字: 值`（也可用 \\n 分隔）")
	method := fs.String("method", "GET", "请求方法：GET / POST")
	body := fs.String("body", "", "POST 请求体")
	raw := fs.Bool("raw", false, "只打印应答原文，不做取值")
	timeout := fs.Duration("timeout", 5*time.Second, "单次请求超时")
	fs.Parse(args)

	labels := map[string]string{
		"path":    *path,
		"format":  *format,
		"method":  *method,
		"body":    *body,
		"headers": strings.ReplaceAll(*headers, `\n`, "\n"),
		"timeout": timeout.String(),
	}
	dt, err := parseDataType(*typ)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}

	var names []string
	if *raw {
		// -raw 只关心「对方到底回了什么」：按 text 取整段，取值路径为空。
		// 这样不用先猜格式就能把原始应答打出来——调试的第一步就是这一步。
		*format = "text"
		labels["format"] = "text"
		dt = model.TypeString
		names = []string{""}
	} else {
		for _, f := range strings.Split(*fields, ",") {
			f = strings.TrimSpace(f)
			if f == "" && *format != "text" {
				continue
			}
			names = append(names, f)
		}
		if len(names) == 0 {
			if *format == "text" {
				names = []string{""}
			} else {
				fmt.Fprintln(os.Stderr, "-field 必填（json 用 data.temp 这样的点路径，form 用键名）")
				os.Exit(2)
			}
		}
	}

	ch := model.Channel{
		ID: "ch-http", Protocol: "http",
		Transport: model.Transport{Kind: "tcp", Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	points := make([]model.Point, 0, len(names))
	refs := make([]driver.PointRef, 0, len(names))
	for i, n := range names {
		id := n
		if id == "" {
			id = "value"
		}
		// 点位 ID 只用于输出，取一个不会与路径里的点号冲突的名字。
		id = fmt.Sprintf("f%d", i)
		points = append(points, model.Point{
			ID: id, Address: model.Address{Kind: model.AddressSymbol, Path: n},
			DataType: dt, Enabled: true,
		})
		refs = append(refs, driver.PointRef{ID: id})
	}

	c, err := httpdrv.New().Open(context.Background(), driver.OpenConfig{
		Channel: ch,
		Device: model.Device{ID: "selfcheck", ChannelID: ch.ID,
			Interval: model.Duration(time.Second), Enabled: true,
			Labels: labels, Points: points},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置错误: %v\n", err)
		os.Exit(1)
	}
	defer c.Close()

	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "read", Points: refs}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "请求失败: %v\n", err)
		os.Exit(1)
	}
	for i, s := range samples {
		name := names[i]
		if name == "" {
			name = "(整段)"
		}
		if s.Err != nil {
			fmt.Fprintf(os.Stderr, "%s 错误: %v\n", name, s.Err)
			continue
		}
		if *raw {
			fmt.Println(s.Value.Text)
			continue
		}
		fmt.Printf("%s = %v\n", name, s.Value)
	}
}
