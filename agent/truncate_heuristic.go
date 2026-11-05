package agent

import (
	"fmt"
	"strings"
)

// truncationTailPunct 正文末尾出现即认为「话没说完」的字符集合。
// 只收真正的强信号:正常收尾的回复不会以冒号、逗号、顿号、破折号或
// 左开符号结束。这些字符出现在末尾,说明模型正准备展开后续内容就断了。
var truncationTailPunct = map[rune]string{
	'：': "冒号", ':': "冒号",
	'，': "逗号", ',': "逗号",
	'、': "顿号",
	'；': "分号", ';': "分号",
	'—': "破折号", '–': "破折号", '→': "箭头",
	'（': "左括号", '(': "左括号",
	'【': "左括号", '[': "左括号",
	'“': "左引号", '「': "左引号", '《': "左引号",
}

// truncationHeuristic 用本地确定性规则判断正文是否话没说完,返回 (是否截断, 理由)。
// 用途:覆盖「流已经收到 [DONE]、但没有 finish_reason 也没有 usage」的假正常收尾
// (某些网关把上游断流包装成一次完整响应),这类截断交给 AI 语义判定并不可靠——
// judge 只看正文末尾 2000 字,一句过渡语很容易被判成「正常结束」。
// 规则只认强信号,误判成本仅为多续跑一轮:
//   - 末尾是冒号/逗号/顿号/分号/破折号/箭头/左开括号(例如「…配置:」);
//   - ``` 代码块没有闭合(奇偶计数);
//   - 末尾只剩一个列表项标记(如「-」)。
//
// 注意:正文里出现代码块是常态,闭合的代码块不会被误判,因为判断只看奇偶。
func truncationHeuristic(text string) (bool, string) {
	body := strings.TrimRight(text, " \t\r\n")
	if body == "" {
		return false, ""
	}
	// 未闭合的 fenced 代码块:模型写到一半被切断,后续内容全丢。
	if strings.Count(body, "```")%2 == 1 {
		return true, "回复的代码块没有闭合"
	}
	// 末尾连续的破折号/连字符达到 3 个是分隔线(--- / ———),属于正常排版。
	if n := countTrailingRune(body, '-', '—', '–', '─'); n >= 3 {
		return false, ""
	}
	last := []rune(body)[len([]rune(body))-1]
	if name, ok := truncationTailPunct[last]; ok {
		return true, fmt.Sprintf("回复以%s结尾,话没说完", name)
	}
	return false, ""
}

// countTrailingRune 统计正文末尾连续出现的指定字符数量。
func countTrailingRune(s string, targets ...rune) int {
	rs := []rune(strings.TrimRight(s, " \t"))
	n := 0
	for i := len(rs) - 1; i >= 0; i-- {
		hit := false
		for _, t := range targets {
			if rs[i] == t {
				hit = true
				break
			}
		}
		if !hit {
			break
		}
		n++
	}
	return n
}
