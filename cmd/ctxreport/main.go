// Command ctxreport 分析上下文埋点日志(%AppData%\Felix\logs\ctx-*.jsonl),
// 输出上下文管理的实际效果报告:占用分布、估算偏差、压缩收益、工具回填节省率、
// 缓存命中率与可疑信号。
//
// 用法:
//
//	go run ./cmd/ctxreport              // 分析默认目录
//	go run ./cmd/ctxreport -dir <路径>  // 指定日志目录
//	go run ./cmd/ctxreport -conv <id>   // 只看某个对话
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// record 一条埋点(JSON 对象)。
type record map[string]any

func num(r record, k string) float64 {
	switch v := r[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}

func str(r record, k string) string {
	s, _ := r[k].(string)
	return s
}

func flagBool(r record, k string) bool {
	b, _ := r[k].(bool)
	return b
}

// load 读取目录下全部 ctx-*.jsonl(按文件名顺序,即按天分片)。
func load(dir string) ([]record, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, "ctx-") && strings.HasSuffix(n, ".jsonl") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var all []record
	for _, n := range names {
		f, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			if len(sc.Bytes()) == 0 {
				continue
			}
			var r record
			if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
				continue // 半行/损坏行跳过
			}
			all = append(all, r)
		}
		f.Close()
	}
	return all, nil
}

// percentiles 返回 p50/p90/max(输入会就地排序)。
func percentiles(v []float64) (p50, p90, max float64) {
	if len(v) == 0 {
		return 0, 0, 0
	}
	sort.Float64s(v)
	pick := func(q float64) float64 {
		i := int(q * float64(len(v)-1))
		return v[i]
	}
	return pick(0.5), pick(0.9), v[len(v)-1]
}

func fmtPct(v float64) string { return fmt.Sprintf("%.0f%%", v*100) }

func main() {
	dir := flag.String("dir", "", "日志目录(空 = %AppData%\\Felix\\logs)")
	conv := flag.String("conv", "", "只分析指定对话 id")
	flag.Parse()

	logDir := *dir
	if logDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			fmt.Println("无法定位用户配置目录:", err)
			return
		}
		logDir = filepath.Join(base, "Felix", "logs")
	}
	recs, err := load(logDir)
	if err != nil {
		fmt.Println("读取日志失败:", err)
		return
	}
	if *conv != "" {
		filtered := recs[:0]
		for _, r := range recs {
			if str(r, "conv") == *conv {
				filtered = append(filtered, r)
			}
		}
		recs = filtered
	}
	if len(recs) == 0 {
		fmt.Printf("没有可分析的埋点记录(%s)\n", logDir)
		fmt.Println("提示:确认设置里「上下文埋点」未被关闭,且已经跑过对话。")
		return
	}

	// 按事件类型归集
	var (
		requests, rounds, llms, compacts, toolResults []record
		requestEnds, overflows                        []record
		convs                                         = map[string]int{}
		first, last                                   time.Time
	)
	for _, r := range recs {
		if c := str(r, "conv"); c != "" {
			convs[c]++
		}
		if ts, err := time.Parse(time.RFC3339Nano, str(r, "t")); err == nil {
			if first.IsZero() || ts.Before(first) {
				first = ts
			}
			if ts.After(last) {
				last = ts
			}
		}
		switch str(r, "kind") {
		case "request":
			requests = append(requests, r)
		case "round":
			rounds = append(rounds, r)
		case "llm":
			llms = append(llms, r)
		case "compact":
			compacts = append(compacts, r)
		case "tool_result":
			toolResults = append(toolResults, r)
		case "request_end":
			requestEnds = append(requestEnds, r)
		case "overflow":
			overflows = append(overflows, r)
		}
	}

	fmt.Println("==================== 上下文管理效果报告 ====================")
	if !first.IsZero() {
		fmt.Printf("时间范围 : %s ~ %s(跨度 %s)\n",
			first.Local().Format("2006-01-02 15:04"),
			last.Local().Format("2006-01-02 15:04"),
			last.Sub(first).Round(time.Minute))
	}
	fmt.Printf("样本     : %d 条事件 / %d 个对话 / %d 次请求 / %d 轮模型调用\n",
		len(recs), len(convs), len(requests), len(llms))

	/* ---------- 1. 上下文占用 ---------- */
	fmt.Println("\n[1] 上下文占用(每轮模型调用前)")
	var pressRatio, usedRatio []float64
	for _, r := range rounds {
		if b := num(r, "msgBudget"); b > 0 {
			usedRatio = append(usedRatio, num(r, "estMsgs")/b)
		}
		pressRatio = append(pressRatio, num(r, "pressure"))
	}
	if p50, p90, mx := percentiles(append([]float64{}, usedRatio...)); len(usedRatio) > 0 {
		fmt.Printf("  消息占用 / 消息预算: p50 %s · p90 %s · max %s\n", fmtPct(p50), fmtPct(p90), fmtPct(mx))
	}
	if p50, p90, mx := percentiles(append([]float64{}, pressRatio...)); len(pressRatio) > 0 {
		fmt.Printf("  上下文压力(0~1)  : p50 %.2f · p90 %.2f · max %.2f\n", p50, p90, mx)
	}
	if len(requests) > 0 {
		var fixedPct []float64
		for _, r := range requests {
			if lim := num(r, "ctxLimit"); lim > 0 {
				fixedPct = append(fixedPct, num(r, "fixed")/lim)
			}
		}
		if p50, p90, mx := percentiles(fixedPct); len(fixedPct) > 0 {
			fmt.Printf("  固定开销(system+工具schema)占窗口: p50 %s · p90 %s · max %s\n", fmtPct(p50), fmtPct(p90), fmtPct(mx))
		}
	}

	/* ---------- 2. 估算偏差 ---------- */
	fmt.Println("\n[2] 估算偏差(真实 prompt_tokens ÷ 发送前估算)")
	var ratios []float64
	for _, r := range llms {
		if v := num(r, "ratio"); v > 0 {
			ratios = append(ratios, v)
		}
	}
	if p50, p90, mx := percentiles(append([]float64{}, ratios...)); len(ratios) > 0 {
		fmt.Printf("  ratio: p50 %.2f · p90 %.2f · max %.2f(>1 表示估算偏低)\n", p50, p90, mx)
		if p50 > 1.25 {
			fmt.Println("  ⚠ 估算系统性偏低:压缩触发时机可能偏晚,建议调低压缩阈值或加固估算器")
		} else if p50 < 0.75 {
			fmt.Println("  ⚠ 估算系统性偏高:压缩可能过于频繁,浪费上下文空间")
		} else {
			fmt.Println("  ✓ 估算偏差在可接受范围(0.75~1.25)")
		}
	}

	/* ---------- 3. 缓存命中 ---------- */
	fmt.Println("\n[3] 前缀缓存命中率(按轮)")
	var cacheRates []float64
	for _, r := range llms {
		if num(r, "cacheHit")+num(r, "cacheMiss") > 0 {
			cacheRates = append(cacheRates, num(r, "cacheRate"))
		}
	}
	if p50, p90, _ := percentiles(append([]float64{}, cacheRates...)); len(cacheRates) > 0 {
		avg := 0.0
		for _, v := range cacheRates {
			avg += v
		}
		avg /= float64(len(cacheRates))
		fmt.Printf("  p50 %s · p90 %s · 均值 %s(样本 %d 轮)\n", fmtPct(p50), fmtPct(p90), fmtPct(avg), len(cacheRates))
		if avg < 0.35 {
			fmt.Println("  ⚠ 命中率偏低:检查是否压缩过于频繁、system prompt 是否含易变内容")
		}
	}

	/* ---------- 4. 压缩 ---------- */
	fmt.Println("\n[4] 压缩事件")
	byReason := map[string]int{}
	var savedTok, compactMs []float64
	failed := 0
	for _, r := range compacts {
		reason := str(r, "reason")
		if reason == "" {
			reason = "unknown"
		}
		byReason[reason]++
		compactMs = append(compactMs, num(r, "ms"))
		if !flagBool(r, "summaryOk") {
			failed++
		}
		_ = savedTok
	}
	if len(compacts) == 0 {
		fmt.Println("  未发生压缩")
	} else {
		keys := make([]string, 0, len(byReason))
		for k := range byReason {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s %d 次", k, byReason[k]))
		}
		fmt.Printf("  触发: %s(合计 %d 次 / %d 次请求)\n", strings.Join(parts, " · "), len(compacts), len(requests))
		var removed, covered []float64
		for _, r := range compacts {
			removed = append(removed, num(r, "removed"))
			covered = append(covered, num(r, "covered"))
		}
		r50, r90, rmax := percentiles(removed)
		c50, _, _ := percentiles(covered)
		m50, m90, _ := percentiles(compactMs)
		fmt.Printf("  移除消息数: p50 %.0f · p90 %.0f · max %.0f;覆盖前端条数 p50 %.0f\n", r50, r90, rmax, c50)
		fmt.Printf("  耗时: p50 %.0fms · p90 %.0fms;摘要失败 %d 次(%s)\n", m50, m90, failed,
			fmtPct(float64(failed)/float64(len(compacts))))
	}

	/* ---------- 5. 工具结果回填 ---------- */
	fmt.Println("\n[5] 工具结果回填(上下文最大消耗项)")
	var rawSum, fedSum float64
	cachedN := 0
	perTool := map[string][2]float64{} // 工具名 → {原文, 回填}
	for _, r := range toolResults {
		raw := num(r, "rawChars")
		fed := num(r, "fedChars")
		rawSum += raw
		fedSum += fed
		if flagBool(r, "cached") {
			cachedN++
		}
		t := str(r, "tool")
		v := perTool[t]
		perTool[t] = [2]float64{v[0] + raw, v[1] + fed}
	}
	if len(toolResults) > 0 {
		fmt.Printf("  调用 %d 次:原文 %.1f 万字符 → 回填 %.1f 万字符(节省 %s)\n",
			len(toolResults), rawSum/10000, fedSum/10000, fmtPct(1-fedSum/maxF(rawSum, 1)))
		fmt.Printf("  完整结果落盘(可按需 read)比例: %s\n", fmtPct(float64(cachedN)/float64(len(toolResults))))
		type kv struct {
			name string
			v    [2]float64
		}
		list := make([]kv, 0, len(perTool))
		for k, v := range perTool {
			list = append(list, kv{k, v})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].v[1] > list[j].v[1] })
		fmt.Println("  回填体积 Top5:")
		for i, it := range list {
			if i >= 5 {
				break
			}
			fmt.Printf("    %-22s 回填 %6.1fK 字符 / 原文 %6.1fK(%s)\n",
				it.name, it.v[1]/1000, it.v[0]/1000, fmtPct(1-it.v[1]/maxF(it.v[0], 1)))
		}
	}

	/* ---------- 6. 请求 ---------- */
	fmt.Println("\n[6] 请求分布")
	if len(requestEnds) > 0 {
		var roundsN, promptTok, cacheRate, ms []float64
		errs := 0
		for _, r := range requestEnds {
			roundsN = append(roundsN, num(r, "rounds"))
			promptTok = append(promptTok, num(r, "promptTok"))
			cacheRate = append(cacheRate, num(r, "cacheRate"))
			ms = append(ms, num(r, "ms"))
			if str(r, "err") != "" {
				errs++
			}
		}
		p50, p90, mx := percentiles(roundsN)
		fmt.Printf("  轮数: p50 %.0f · p90 %.0f · max %.0f\n", p50, p90, mx)
		p50, p90, _ = percentiles(promptTok)
		fmt.Printf("  单请求累计输入 token: p50 %.1fK · p90 %.1fK\n", p50/1000, p90/1000)
		p50, p90, _ = percentiles(ms)
		fmt.Printf("  耗时: p50 %.1fs · p90 %.1fs;失败请求 %d\n", p50/1000, p90/1000, errs)
		_ = cacheRate
	}
	if len(overflows) > 0 {
		rec := 0
		for _, r := range overflows {
			if flagBool(r, "recovered") {
				rec++
			}
		}
		fmt.Printf("  ⚠ 上下文超窗 %d 次(自救 %d 次):窗口配置可能偏大,建议在设置里调小输入上限\n", len(overflows), rec)
	}

	/* ---------- 7. 结论 ---------- */
	fmt.Println("\n[7] 结论")
	verdicts := make([]string, 0, 4)
	if len(requests) > 0 && len(compacts) > 0 {
		rate := float64(len(compacts)) / float64(len(requests))
		if rate > 0.5 {
			verdicts = append(verdicts, fmt.Sprintf("压缩触发率 %.0f%%(每次请求平均压缩 %.1f 次),偏高:可提高阈值或减小工具回填", rate*100, rate))
		} else {
			verdicts = append(verdicts, fmt.Sprintf("压缩触发率 %.0f%%,正常", rate*100))
		}
	}
	if rawSum > 0 {
		verdicts = append(verdicts, fmt.Sprintf("工具结果回填节省 %s(原文 %.1f 万 → %.1f 万字符)",
			fmtPct(1-fedSum/rawSum), rawSum/10000, fedSum/10000))
	}
	if len(verdicts) == 0 {
		verdicts = append(verdicts, "样本不足以判断,建议继续积累")
	}
	for _, v := range verdicts {
		fmt.Println("  -", v)
	}
	fmt.Println()
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
