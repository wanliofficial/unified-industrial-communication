package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"uic/internal/driver"
	abbdrv "uic/internal/driver/abb"
	"uic/internal/model"
)

// uic abbread 是 ABB RWS 只读状态驱动的自检命令。
//
// 与其它 *read 同理由：现场最缺「不装第三方软件就能自证链路通 + Digest 认证
// 正确」的手段。配合仓库自带的虚拟控制器（`uic sim -protocol abb-rws`）即可
// 在无真机时跑通整条链路。
//
// 边界：只读，单次读取驱动的 4 个状态资源（面板状态/速度倍率/操作模式/
// RAPID 执行状态）；不轮询、不写、不解析控制器型号。写与更多资源属于后续子轮。
func abbreadCmd(args []string) {
	fs := flag.NewFlagSet("abbread", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:15023", "控制器地址 host:port")
	user := fs.String("user", "Default User", "HTTP Digest 用户名（RWS 文档示例默认值）")
	pass := fs.String("pass", "robotics", "HTTP Digest 口令")
	probe := fs.Bool("probe", false, "只做连通性探测（Probe：GET ctrlstate 并校验 HAL JSON + Digest）")
	points := fs.String("points", "", "逗号分隔的资源路径；留空=全部（rw/panel/ctrlstate,rw/panel/speedratio,rw/panel/opmode,rw/rapid/execution）")
	timeout := fs.Duration("timeout", 3*time.Second, "单次事务超时")
	fs.Parse(args)

	ch := model.Channel{
		ID: "ch-abb", Protocol: "abb-rws",
		Transport: model.Transport{Kind: "tcp", Address: *addr},
		Timeout:   model.Duration(*timeout),
	}
	dev := model.Device{
		ID: "selfcheck", ChannelID: ch.ID, Interval: model.Duration(time.Second), Enabled: true,
		Labels: map[string]string{"username": *user, "password": *pass, "timeout": timeout.String()},
	}
	c, err := abbdrv.New().Open(context.Background(), driver.OpenConfig{Channel: ch, Device: dev})
	if err != nil {
		fmt.Fprintf(os.Stderr, "连接失败: %v\n", err)
		os.Exit(1)
	}
	defer c.Close()

	if *probe {
		if err := c.Probe(context.Background()); err != nil {
			fmt.Fprintf(os.Stderr, "探测失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("探测成功: %s 可达，Digest 认证通过，HAL JSON 可解析\n", *addr)
		return
	}

	selected, err := pickResources(*points)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(2)
	}
	refs := make([]driver.PointRef, 0, len(selected))
	for _, p := range selected {
		refs = append(refs, driver.PointRef{
			ID:       p.path,
			Address:  model.Address{Kind: model.AddressSymbol, Path: p.path, Index: -1},
			DataType: p.dt,
		})
	}
	samples, err := c.Read(context.Background(), []driver.ReadSpan{{ID: "read", Points: refs}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取失败: %v\n", err)
		os.Exit(1)
	}
	for _, s := range samples {
		if s.Err != nil {
			fmt.Printf("%s 错误: %v\n", s.PointID, s.Err)
			continue
		}
		if s.Value.Type == model.TypeString {
			fmt.Printf("%s = %q\n", s.PointID, s.Value.Text)
		} else {
			fmt.Printf("%s = %v\n", s.PointID, s.Value.Num)
		}
	}
}

type resPoint struct {
	path string
	dt   model.DataType
}

// pickResources 把 -points 解析成资源点列表；空则取驱动支持的全部资源。
func pickResources(spec string) ([]resPoint, error) {
	if strings.TrimSpace(spec) == "" {
		all := abbdrv.ResourcePaths()
		out := make([]resPoint, 0, len(all))
		for _, p := range all {
			r, err := resourcePoint(p)
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, nil
	}
	var out []resPoint
	for _, raw := range strings.Split(spec, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		r, err := resourcePoint(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("未指定任何资源")
	}
	return out, nil
}

// resourcePoint 用驱动的封闭资源表校验路径，并按资源取值类别选平台类型
// （文本枚举→string，数值→uint16）。路径与类型都来自驱动，避免自检命令
// 与驱动的口径各写一套。
func resourcePoint(path string) (resPoint, error) {
	r, ok := abbdrv.LookupResource(path)
	if !ok {
		return resPoint{}, fmt.Errorf("未知资源 %q（支持：%s）\n要列出全部支持资源可用 -points 留空",
			path, strings.Join(abbdrv.ResourcePaths(), ", "))
	}
	dt := model.TypeString
	if r.Kind.String() == "number" {
		dt = model.TypeUint16
	}
	return resPoint{path: r.Path, dt: dt}, nil
}
