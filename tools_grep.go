package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	grepHitLimit  = 200
	grepFileLimit = 2 << 20
	grepPageBytes = 32000
)

func registerGrepTool() {
	registerTool(&Tool{
		Name: "grep", ReadOnly: true,
		Schema: json.RawMessage(`{
			"type":"object",
			"properties":{
				"pattern":{"type":"string","description":"逐行匹配 Go RE2 正则,不支持前瞻、后顾及反向引用;每行只计一次"},
				"dir":{"type":"string","description":"搜索目录;相对工作区或绝对路径,默认工作区根目录"},
				"mode":{"type":"string","enum":["content","files","count"],"description":"content(默认)列命中行,files 列文件,count 只统计命中行数和文件数"},
				"include":{"type":"string","description":"只搜文件名匹配此 glob 的文件(如 *.go);含 / 时匹配相对 dir 的路径,支持 **"},
				"exclude":{"type":"string","description":"排除匹配此 glob 的文件,规则同 include"},
				"literal":{"type":"boolean","description":"按字面量匹配,不解释正则语法"},
				"case_sensitive":{"type":"boolean","description":"区分大小写,默认 false"},
				"context":{"type":"integer","minimum":0,"maximum":10,"description":"content 每个命中前后各附带的行数,默认 0;上下文用 - 标示,重叠处合并"},
				"cursor":{"type":"string","description":"续扫起点(上次返回的首个未扫描相对路径),新扫描段 offset 从 0 开始"},
                "offset":{"type":"integer","minimum":0,"description":"跳过前 N 条匹配(files 按文件计),默认 0"},
				"limit":{"type":"integer","minimum":1,"maximum":200,"description":"本页最多列出多少条,默认 200;不影响总计"}
			},"required":["pattern"]
		}`),
		Handler: runGrep,
	})
}

type grepOptions struct {
	Cursor                               string
	Pattern, Dir, Mode, Include, Exclude string
	Literal                              bool
	CaseSensitive                        bool `json:"case_sensitive"`
	Offset, Limit, Context               int
}

type grepSearch struct {
	nextFile string
	grepOptions
	re                                  *regexp.Regexp
	buf                                 []byte
	entries                             []string
	matches, files, listed, pageBytes   int
	binary, large, failed, bytesScanned int
	stopped                             bool
}

func runGrep(ctx context.Context, args json.RawMessage) (string, error) {
	p := grepOptions{Limit: grepHitLimit}
	if err := decodeToolArgs(args, &p); err != nil {
		return "", err
	}
	if strings.TrimSpace(p.Pattern) == "" {
		return "", fmt.Errorf("pattern 不能为空")
	}
	p.Mode = strings.TrimSpace(p.Mode)
	switch p.Mode {
	case "", "content":
		p.Mode = "content"
	case "files", "count":
	default:
		return "", fmt.Errorf("mode 只能是 content / files / count,收到 %q", p.Mode)
	}
	if p.Offset < 0 || p.Limit < 1 || p.Limit > grepHitLimit {
		return "", fmt.Errorf("offset 不能为负数,limit 应为 1~%d", grepHitLimit)
	}
	if p.Context < 0 || p.Context > 10 {
		return "", fmt.Errorf("context 应为 0~10")
	}
	if err := validateGlob(p.Include); err != nil {
		return "", fmt.Errorf("include: %w", err)
	}
	if err := validateGlob(p.Exclude); err != nil {
		return "", fmt.Errorf("exclude: %w", err)
	}
	if p.Literal {
		p.Pattern = regexp.QuoteMeta(p.Pattern)
	}
	compile := compileRegex
	if p.CaseSensitive {
		compile = regexp.Compile
	}
	re, err := compile(p.Pattern)
	if err != nil {
		return "", fmt.Errorf("pattern: %w", err)
	}
	if strings.TrimSpace(p.Dir) == "" {
		p.Dir = ctxWorkspace(ctx)
	}
	root, err := resolveInWorkspace(ctx, p.Dir)
	if err != nil {
		return "", err
	}
	s := grepSearch{grepOptions: p, re: re}
	resume := p.Cursor
	stats, err := walkFiles(ctx, root, func(full, rel string, d os.DirEntry) error {
		if d.IsDir() || (p.Include != "" && !matchFileGlob(p.Include, rel)) || (p.Exclude != "" && matchFileGlob(p.Exclude, rel)) {
			return nil
		}
		if resume != "" {
			if rel != resume {
				return nil
			}
			resume = ""
		}
		if err := s.scanFile(ctx, full, rel, d); err != nil {
			s.failed++
		}
		if s.stopped || walkCanceled(ctx) {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if walkCanceled(ctx) {
		return "搜索已取消，结果不完整", nil
	}
	if resume != "" {
		return "", fmt.Errorf("cursor 对应文件不存在或搜索范围已改变,请重新搜索")
	}
	s.failed += stats.Failed
	return s.render(stats.Hidden), nil
}

// 按文件大小限制读取,整次搜索复用一块有界缓冲。先探测再计文本预算,避免二进制挤掉源文件。
func (s *grepSearch) scanFile(ctx context.Context, full, rel string, d os.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		s.failed++
		return nil
	}
	if info.Size() > grepFileLimit {
		s.large++
		return nil
	}
	f, err := os.Open(full)
	if err != nil {
		return err
	}
	defer f.Close()
	size := int(info.Size())
	if cap(s.buf) < size {
		s.buf = make([]byte, max(size, 64<<10))
	}
	data := s.buf[:size]
	probe := data[:min(size, 8192)]
	if _, err := io.ReadFull(f, probe); err != nil {
		return err
	}
	if looksBinaryBytes(probe) {
		s.binary++
		return nil
	}
	if s.bytesScanned+size > grepScanBytesLimit {
		s.stopped = true
		s.nextFile = rel
		return nil
	}
	s.bytesScanned += size
	if _, err := io.ReadFull(f, data[len(probe):]); err != nil {
		return err
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	// 上下文按行号合并;环形缓冲只保存最近几行的切片,不会复制大行。
	var previous [10][]byte
	lastShown, showThrough := 0, 0
	matched := false
	for lineNo := 1; len(data) > 0 && !walkCanceled(ctx); lineNo++ {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte{'\n'})
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if s.re.Match(line) {
			s.matches++
			if !matched {
				matched = true
				s.files++
			}
			if s.Mode == "files" {
				if s.onPage(s.files) {
					s.add(rel)
					s.listed++
				}
				break
			}
			if s.Mode == "content" && s.onPage(s.matches) {
				for n := max(lastShown+1, lineNo-s.Context); n < lineNo; n++ {
					s.addContext(rel, n, previous[n%len(previous)])
				}
				s.add(fmt.Sprintf("%s:%d: %s", rel, lineNo, grepSnippet(line, s.re.FindIndex(line))))
				s.listed++
				lastShown, showThrough = lineNo, lineNo+s.Context
			}
		}
		if s.Context > 0 && s.Mode == "content" {
			if lineNo <= showThrough && lineNo > lastShown {
				s.addContext(rel, lineNo, line)
				lastShown = lineNo
			}
			previous[lineNo%len(previous)] = line
		}
	}
	return nil
}

func (s *grepSearch) onPage(n int) bool {
	return n > s.Offset && s.listed < s.Limit && s.pageBytes < grepPageBytes
}

func (s *grepSearch) addContext(rel string, n int, line []byte) {
	s.add(fmt.Sprintf("%s-%d- %s", rel, n, grepSnippet(line, []int{0, 0})))
}

func (s *grepSearch) add(text string) {
	s.entries = append(s.entries, text)
	s.pageBytes += len(text) + 1
}
func (s *grepSearch) render(hidden int) string {
	var b strings.Builder
	if s.stopped || s.failed > 0 || s.large > 0 {
		b.WriteString("结果不完整: ")
	}
	if s.stopped {
		fmt.Fprintf(&b, "已达 %d MB 扫描预算,下一段 cursor=%q,offset=0(本段翻页保留原 cursor)。", grepScanBytesLimit>>20, s.nextFile)
	}
	if s.failed > 0 {
		fmt.Fprintf(&b, "%d 项未能读取。", s.failed)
	}
	if s.large > 0 {
		fmt.Fprintf(&b, "跳过 %d 个超过 %d MB 的文件。", s.large, grepFileLimit>>20)
	}
	if s.binary > 0 {
		fmt.Fprintf(&b, "跳过 %d 个二进制文件。", s.binary)
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "已隐藏 %d 项。", hidden)
	}
	if b.Len() > 0 {
		b.WriteByte('\n')
	}
	if s.files == 0 {
		return b.String() + "已搜索范围内未找到匹配"
	}
	total, unit := s.matches, "条"
	if s.Mode == "files" {
		total, unit = s.files, "个"
		fmt.Fprintf(&b, "共 %d 个文件命中", total)
	} else {
		fmt.Fprintf(&b, "共 %d 条匹配", total)
	}
	if s.Mode == "count" {
		fmt.Fprintf(&b, ",分布在 %d 个文件", s.files)
		return b.String()
	}
	n := s.listed
	end := s.Offset + n
	switch {
	case n == 0:
		fmt.Fprintf(&b, ",offset=%d 已越过末条", s.Offset)
	case s.Offset > 0:
		fmt.Fprintf(&b, ",本次列出第 %d~%d %s", s.Offset+1, end, unit)
	case n < total:
		fmt.Fprintf(&b, ",本次列出前 %d %s", n, unit)
	}
	if end < total {
		fmt.Fprintf(&b, ",其余 %d %s未列出,继续翻页用 offset=%d", total-end, unit, end)
	}
	if n > 0 {
		b.WriteString(":\n")
		b.WriteString(strings.Join(s.entries, "\n"))
	}
	return b.String()
}

// grepSnippet 以第一个命中为中心截取;只解码窗口附近的字符,避免把整条超长行转成 []rune。
func grepSnippet(line []byte, hit []int) string {
	const width = 120
	start, end := hit[0], hit[0]
	budget := width
	for end < hit[1] && budget > 0 {
		_, size := utf8.DecodeRune(line[end:])
		end += size
		budget--
	}
	for range budget / 2 {
		if start == 0 {
			break
		}
		_, size := utf8.DecodeLastRune(line[:start])
		start -= size
		budget--
	}
	for end < len(line) && budget > 0 {
		_, size := utf8.DecodeRune(line[end:])
		end += size
		budget--
	}
	for start > 0 && budget > 0 {
		_, size := utf8.DecodeLastRune(line[:start])
		start -= size
		budget--
	}
	s := string(line[start:end])
	if start > 0 {
		s = "…" + s
	}
	if end < len(line) {
		s += "…"
	}
	return s
}
