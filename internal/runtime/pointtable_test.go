package runtime

import (
	"testing"

	"uic/internal/driver"
	"uic/internal/model"
	"uic/internal/pointtable"
)

// 驱动声明「只用寄存器寻址」且 PointFields 给出 `address.area` 枚举时，
// 枚举里每个区名都必须能被 pointtable 的文本地址解析成 register。
//
// 为什么需要它：驱动的 AddressKinds/PointFields 与 pointtable 策略是两处
// 独立维护的事实，漂移有两种表现——导入直接失败（IEC 101/104 的
// `step-command` 曾漏在策略白名单里），或导入看似成功、实际生成符号地址，
// 直到驱动 Open 才报 address_error（DNP3 的连字符区名、MC 的 zr/sw/sb 曾
// 漏在全局区名并集之外）。两者都不会被「驱动自身的回环测试」发现：那些
// 测试直接构造 model.Address，根本不走文本解析。
//
// 用 `area:0` + uint16 探针即可；字区/位区都应当先通过导入期校验。唯一
// 例外是 S7 的 `db`——DB 号必须紧跟在 db 后（`db1:0`），单独写 `db:0` 不是
// 合法地址（splitRegisterPrefix 也刻意不把它当成 DB 号）。
func TestPointFieldAreasParseAsRegister(t *testing.T) {
	if err := RegisterBuiltins(); err != nil {
		t.Fatalf("register builtins: %v", err)
	}
	checked := 0
	for _, m := range driver.List() {
		if len(m.AddressKinds) != 1 || m.AddressKinds[0] != model.AddressRegister {
			continue
		}
		for _, f := range m.PointFields {
			if f.Name != "address.area" || f.Type != "enum" {
				continue
			}
			for _, area := range f.Enum {
				expr := area + ":0"
				if area == "db" {
					expr = "db1:0"
				}
				a, err := pointtable.ParseAddress(expr, model.TypeUint16, m.ID)
				if err != nil {
					t.Errorf("%s: 区名 %q（探针 %q）解析失败: %v", m.ID, area, expr, err)
					continue
				}
				if a.Kind != model.AddressRegister {
					t.Errorf("%s: 区名 %q（探针 %q）解析成 %s，驱动只接受 register",
						m.ID, area, expr, a.Kind)
					continue
				}
				checked++
			}
		}
	}
	// 低于阈值说明枚举没被读到（例如 PointFields 字段名变了），这条守护
	// 会静默失效——比断言失败更危险。
	if checked < 40 {
		t.Fatalf("只检查了 %d 个区名，驱动枚举可能没被读到", checked)
	}
}
