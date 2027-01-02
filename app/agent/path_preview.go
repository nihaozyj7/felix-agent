package agent

// pathPreview 只在一条工具调用内跟踪 JSON 字符串边界，不复制或反复解析长编辑正文。
// 参数可能分片、乱序给字段；只认顶层 path 的完整字符串，不匹配正文或 edits 内的同名键。
type pathPreview struct {
	offset, depth, start int
	quoted, escaped      bool
	key, wantPath, done  bool
}

func (p *pathPreview) scan(args string) string {
	for !p.done && p.offset < len(args) {
		c := args[p.offset]
		p.offset++
		if p.quoted {
			switch {
			case p.escaped:
				p.escaped = false
			case c == '\\':
				p.escaped = true
			case c == '"':
				p.quoted = false
				if p.depth != 1 {
					continue
				}
				if p.key {
					p.key = false
					p.wantPath = args[p.start:p.offset] == `"path"`
				} else if p.wantPath {
					p.done = true
					var path string
					if DecodeToolArgs([]byte(args[p.start:p.offset]), &path) == nil {
						return path
					}
				}
			}
			continue
		}
		switch c {
		case '"':
			p.quoted, p.start = true, p.offset-1
		case '{', '[':
			p.depth++
			p.key = p.depth == 1 && c == '{'
		case '}', ']':
			p.depth--
		case ',':
			if p.depth == 1 {
				p.key, p.wantPath = true, false
			}
		}
	}
	return ""
}
