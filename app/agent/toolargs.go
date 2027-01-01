package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
)

/* 工具参数解析:拒绝未知字段
 *
 * 工具参数历史上一律裸 json.Unmarshal:字段名拼错(典型案例是给 grep 传了 path
 * 而它要的是 dir)会被 encoding/json 静默忽略、落回默认值,工具照样「成功」返回,
 * 模型只看到结果范围不对却查不出原因。写工具早已用 DisallowUnknownFields 防这件事
 * (误拼 mode / expected_version 这类保护参数不能退化成无条件覆盖),这里把同一
 * 约束推广到所有工具入口与嵌套参数对象。 */

// DecodeToolArgs 解析工具参数 JSON:出现目标结构体没有声明的字段就返回错误,
// 错误信息里点名该字段并列出可接受的字段,便于模型自查参数名。
//
// args 为空白时按空对象处理(等价于不传参数);「null」照 encoding/json 语义
// 保留零值。
func DecodeToolArgs(args json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		const unknownPrefix = "json: unknown field "
		if msg := err.Error(); strings.HasPrefix(msg, unknownPrefix) {
			name := strings.Trim(strings.TrimPrefix(msg, unknownPrefix), `"`)
			if known := JsonFieldNames(dst); len(known) > 0 {
				return fmt.Errorf("参数里有未知字段 %q;顶层可用参数: %s", name, strings.Join(known, " / "))
			}
			return fmt.Errorf("参数里有未知字段 %q", name)
		}
		return err
	}
	// 一个值后面还跟着别的内容:json.Unmarshal 会报错,这里保持同样严格。
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return fmt.Errorf("参数不是单个 JSON 对象")
	}
	return nil
}

// JsonFieldNames 列出 dst(结构体或指向结构体的指针)接受的顶层 JSON 字段名。
// 嵌入结构体的字段会被提升;没有 json tag 的字段按 encoding/json 的规则用小写名
// (匹配不分大小写,小写形式总能被接受)。
func JsonFieldNames(dst any) []string {
	t := reflect.TypeOf(dst)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	var names []string
	var walk func(rt reflect.Type)
	walk = func(rt reflect.Type) {
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if f.PkgPath != "" { // 未导出字段
				continue
			}
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if tag == "-" {
				continue
			}
			if f.Anonymous && tag == "" {
				ft := f.Type
				if ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct {
					walk(ft)
					continue
				}
			}
			if tag == "" {
				tag = strings.ToLower(f.Name)
			}
			names = append(names, tag)
		}
	}
	walk(t)
	return names
}
