package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 页眉、版本和续读提示也算在回填上限内,不能让完整的一页再次被裁成工具缓存预览。
const (
	readVersionBytes = editMaxBytes
	readBodyChars    = readMaxChars - 512
)

func registerReadTool() {
	registerTool(&Tool{
		Name:     "read",
		ReadOnly: true,
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": { "type": "string", "description": "文件路径(相对工作区或绝对路径)" },
				"start_line": { "type": "integer", "minimum": 1, "description": "起始行号(从 1 开始);指定行列范围时显示行号" },
				"end_line": { "type": "integer", "minimum": 1, "description": "结束行号(含);省略读到文件末尾或本页上限" },
				"start_column": { "type": "integer", "minimum": 1, "description": "起始行内的字符位置(从 1 开始,按 Unicode 码点计),用于续读超长行" },
				"force": { "type": "boolean", "description": "强制返回本页正文,跳过重复读取提示" }
			},
			"required": ["path"]
		}`),
		Handler: handleRead,
	})
}

type readRange struct {
	start, end, column int
	numbered           bool
}

func handleRead(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Path   string `json:"path"`
		Start  *int   `json:"start_line"`
		End    *int   `json:"end_line"`
		Column *int   `json:"start_column"`
		Force  bool   `json:"force"`
	}
	if err := decodeToolArgs(args, &p); err != nil {
		return "", err
	}
	r := readRange{start: 1, column: 1, numbered: p.Start != nil || p.End != nil || p.Column != nil}
	if p.Start != nil {
		r.start = *p.Start
	}
	if p.End != nil {
		r.end = *p.End
	}
	if p.Column != nil {
		r.column = *p.Column
	}
	if r.start < 1 || r.column < 1 || (p.End != nil && r.end < 1) {
		return "", fmt.Errorf("start_line、end_line 和 start_column 必须从 1 开始")
	}
	if r.end > 0 && r.start > r.end {
		return "", fmt.Errorf("start_line(%d) 大于 end_line(%d)", r.start, r.end)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	full, err := resolveInWorkspace(ctx, p.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s 是目录,请用 ls 查看", p.Path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s 不是普通文件", p.Path)
	}
	if notice := imageFileNotice(full); notice != "" {
		return notice, nil
	}
	f, err := os.Open(full)
	if err != nil {
		return "", err
	}
	defer f.Close()

	// 小文件从同一份字节快照计算版本并取页。即使 stat 后文件长大也不无界读入。
	var source io.Reader = f
	total := -1
	header := ""
	if info.Size() <= readVersionBytes {
		raw, err := io.ReadAll(io.LimitReader(f, readVersionBytes+1))
		if err != nil {
			return "", err
		}
		if len(raw) > readVersionBytes {
			return "", fmt.Errorf("读取期间文件大小变化,请重试")
		}
		if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
			return "", errReadEncoding
		}
		header = "version=" + fileVersion(raw) + "\n"
		total = bytes.Count(raw, []byte{'\n'})
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			total++
		}
		source = bytes.NewReader(raw)
	}
	br := bufio.NewReaderSize(source, 32<<10)
	if probe, _ := br.Peek(8192); looksBinaryBytes(probe) {
		return "", errReadEncoding
	}
	page, err := readTextPage(ctx, br, r, total)
	if err != nil {
		return "", err
	}
	page.header = header + page.header
	return dedupReadPage(ctx, full, r, p.Force, page), nil
}

var errReadEncoding = fmt.Errorf("文件包含二进制数据或无效 UTF-8,read 只支持 UTF-8 文本")

type textPage struct{ header, body, footer string }

// 跳过前缀时只扫描换行符,不为整行分配内存。即使单行有几百 MB 也能跳至下一行。
func readTextPage(ctx context.Context, br *bufio.Reader, r readRange, total int) (textPage, error) {
	var page textPage
	line := 1
	var partial bool
skip:
	for line < r.start {
		if err := ctx.Err(); err != nil {
			return page, err
		}
		chunk, err := br.ReadSlice('\n')
		switch err {
		case nil:
			partial = false
			line++
		case bufio.ErrBufferFull:
			partial = true
		case io.EOF:
			if len(chunk) > 0 || partial {
				line++
			}
			total = line - 1
			break skip
		default:
			return page, err
		}
	}

	var body strings.Builder
	remaining := readBodyChars
	last := line - 1
	for r.end == 0 || line <= r.end {
		if _, err := br.Peek(1); err == io.EOF {
			total = line - 1
			break
		} else if err != nil {
			return page, err
		}
		prefix := ""
		if r.numbered {
			prefix = strconv.Itoa(line) + ": "
		}
		// 给 CRLF 留两位。普通行尽量整行翻页;单行超过整页时才按列拆开。
		budget := remaining - len(prefix) - 2
		if budget <= 0 {
			page.footer = r.next(line, 1)
			break
		}
		column := 1
		if line == r.start {
			column = r.column
		}
		part, err := readLinePart(ctx, br, column, budget)
		if err != nil {
			return page, err
		}
		if part.more && body.Len() > 0 {
			page.footer = r.next(line, 1)
			break
		}
		body.WriteString(prefix)
		body.WriteString(part.text)
		last = line
		remaining -= len(prefix) + part.n
		if part.more {
			page.footer = r.next(line, column+part.n)
			break
		}
		if r.numbered {
			body.WriteByte('\n')
			remaining--
		} else {
			body.WriteString(part.eol)
			remaining -= len(part.eol)
		}
		if part.eol == "" {
			total = line
			break
		}
		line++
	}
	page.body = body.String()
	if last < r.start {
		if r.numbered {
			page.header = fmt.Sprintf("(起始行 %d 超出范围;文件总行数 %d)", r.start, total)
		}
	} else if r.numbered {
		detail := ""
		if total >= 0 {
			detail = fmt.Sprintf(";文件总行数 %d", total)
		}
		if r.column > 1 {
			detail += fmt.Sprintf(";首行从第 %d 列起", r.column)
		}
		page.header = fmt.Sprintf("(行号区间 %d-%d,共 %d 行%s)\n", r.start, last, last-r.start+1, detail)
	}
	return page, nil
}

func (r readRange) next(line, column int) string {
	next := fmt.Sprintf("start_line=%d", line)
	if column > 1 {
		next += fmt.Sprintf(", start_column=%d", column)
	}
	if r.end > 0 {
		next += fmt.Sprintf(", end_line=%d", r.end)
	}
	return "\n…(本页已截断;继续读请传 " + next + ")"
}

type linePart struct {
	text, eol string
	n         int
	more      bool
}

// 只多探一个字符,区分恰好读完和需要续页。
func readLinePart(ctx context.Context, br *bufio.Reader, column, budget int) (linePart, error) {
	var part strings.Builder
	n := 0
	for col := 1; ; col++ {
		if col%4096 == 1 {
			if err := ctx.Err(); err != nil {
				return linePart{}, err
			}
		}
		ch, size, err := br.ReadRune()
		if err != nil && err != io.EOF {
			return linePart{}, err
		}
		var eol string
		if ch == '\n' {
			eol = "\n"
		}
		if ch == '\r' {
			if b, _ := br.Peek(1); len(b) > 0 && b[0] == '\n' {
				_, _ = br.Discard(1)
				eol = "\r\n"
			}
		}
		if err == io.EOF || eol != "" {
			if column > 1 && n == 0 {
				return linePart{}, fmt.Errorf("start_column(%d) 超出范围,该行共 %d 字符", column, col-1)
			}
			return linePart{text: part.String(), n: n, eol: eol}, nil
		}
		if ch == 0 || (ch == utf8.RuneError && size == 1) {
			return linePart{}, errReadEncoding
		}
		if col < column {
			continue
		}
		if n == budget {
			return linePart{text: part.String(), n: n, more: true}, nil
		}
		part.WriteRune(ch)
		n++
	}
}
