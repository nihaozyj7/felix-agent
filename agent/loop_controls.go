package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// 只有单文件记录可以跨明确的无关写入保留。命令、目录和搜索结果仍按全局依赖处理。
type fileRef struct {
	id   int
	path string
	info os.FileInfo
}

func (v *verification) fileRef(name string, args []byte) fileRef {
	ref := fileRef{id: v.evidenceSeq}
	switch name {
	case "write", "edit", "read", "view_image", "ocr":
	default:
		return ref
	}
	var a struct{ Path string }
	if json.Unmarshal(args, &a) != nil || a.Path == "" {
		return ref
	}
	if !filepath.IsAbs(a.Path) {
		if v.workspace == "" {
			return ref
		}
		a.Path = filepath.Join(v.workspace, a.Path)
	}
	// 不保留链接路径的证据（重定向可能改变指向）。
	clean := filepath.Clean(a.Path)
	real, e := filepath.EvalSymlinks(clean)
	if e != nil || real != clean {
		return ref
	}
	if info, e := os.Stat(real); e == nil && info.Mode().IsRegular() {
		ref.path = real
		ref.info = info
	}
	return ref
}
func (v *verification) invalidateWrite(name string, args []byte) {
	if name != "write" && name != "edit" {
		v.invalidate()
		return
	}
	target := v.fileRef(name, args)
	if target.info == nil {
		v.invalidate()
		return
	}
	n := 0
	for i, r := range v.refs {
		if r.info == nil || strings.EqualFold(r.path, target.path) || os.SameFile(r.info, target.info) {
			v.expired++
			continue
		}
		v.refs[n] = r
		v.evidence[n] = v.evidence[i]
		n++
	}
	v.refs = v.refs[:n]
	v.evidence = v.evidence[:n]
	v.failures = nil
}

var externalCommand = regexp.MustCompile(`(?i)\b(?:git(?:\.exe)?\s+(?:(?:-C|--git-dir)\s+\S+\s+)*(?:commit|push)|gh\s+release\s+create|(?:npm|pnpm|yarn|cargo|dotnet)\s+publish|docker\s+push|twine\s+upload)\b`)
var externalTool = regexp.MustCompile(`(?i)(?:^|[_-])(?:push|commit|publish|deploy|create_release)(?:$|[_-])`)

func deliveryOperation(name, shell string, args []byte) bool {
	if strings.HasPrefix(name, "mcp__") {
		return externalTool.MatchString(name)
	}
	if name != shell || shell == "" {
		return false
	}
	var a struct{ Command string }
	return json.Unmarshal(args, &a) == nil && externalCommand.MatchString(a.Command)
}
func (v *verification) hasDelivery() bool {
	for _, c := range v.criteria {
		if strings.HasPrefix(c, "实证：交付：") {
			return true
		}
	}
	return false
}

func (v *verification) save() error {
	if v.persist == nil || v.req.LoopTask == "" {
		return nil
	}
	b, err := json.Marshal(map[string]any{"task": v.req.LoopTask, "request": v.req.Prompt, "criteria": v.criteria, "checks": v.lastChecks, "guidance": v.guidance, "round": v.reviews, "tokens": v.tokens, "expired": v.expired, "seq": v.evidenceSeq, "released": v.released})
	if err != nil {
		return err
	}
	return v.persist(b)
}
func (v *verification) clear() {
	if v.persist != nil {
		_ = v.persist(nil)
	}
}
