package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"
)

func registerWriteTool() {
	registerTool(&Tool{
		Name: "write",
		Schema: json.RawMessage(`{
			"type":"object",
			"properties":{
				"path":{"type":"string","description":"文件路径(相对工作区或绝对路径,工作区外需确认)"},
				"content":{"type":"string","description":"完整内容;显式传空字符串会写入空文件"},
				"mode":{"type":"string","enum":["create","overwrite","upsert"],"description":"create 仅新建;overwrite 仅覆盖已有文件;upsert 新建或覆盖(默认)"},
				"expected_version":{"type":"string","minLength":1,"description":"仅在原文件版本与此值一致时写入"}
			},
			"required":["path","content"]
		}`),
		Handler: handleWrite,
	})
}

// 误拼 mode、expected_version 等保护参数不能退化为无条件覆盖。
func decodeMutation(args json.RawMessage, dst any) error {
	if !json.Valid(args) {
		return fmt.Errorf("写入参数不是有效 JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func handleWrite(ctx context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Path            string  `json:"path"`
		Content         *string `json:"content"`
		Mode            string  `json:"mode"`
		ExpectedVersion *string `json:"expected_version"`
	}
	if err := decodeMutation(args, &p); err != nil {
		return "", err
	}
	if p.Content == nil {
		return "", fmt.Errorf(`content 必须是字符串,不能省略或传 null;写空文件请显式传 "content":""`)
	}
	switch p.Mode {
	case "create":
		if p.ExpectedVersion != nil {
			return "", fmt.Errorf("mode=create 不可指定 expected_version")
		}
	case "", "upsert", "overwrite":
	default:
		return "", fmt.Errorf("mode 只能是 create / overwrite / upsert")
	}
	return mutateFile(ctx, p.Path, p.Mode, p.ExpectedVersion, func(orig []byte, exists bool) ([]byte, string, error) {
		action := "新建"
		if exists {
			action = "覆盖"
		}
		return []byte(*p.Content), fmt.Sprintf("已写入 %s(%s,%d 字符)", p.Path, action, utf8.RuneCountInString(*p.Content)), nil
	})
}

// 同一文件可能由不同对话/协同 agent 通过不同目录别名访问。按真实目录+文件名分桶,
// 同桶从读取到提交串行,不会随访问过的路径数永久增长。
var mutationLocks [128]sync.Mutex
var mutationSeed = maphash.MakeSeed()

func mutationLock(full string) *sync.Mutex {
	if runtime.GOOS == "windows" {
		full = strings.ToLower(full)
	}
	return &mutationLocks[maphash.String(mutationSeed, full)%uint64(len(mutationLocks))]
}

const editMaxBytes = 2 << 20

// mutateFile 统一处理工作区授权、读改写互斥和原子发布。edit 总要读原文;
// write 没指定前置版本时只记录文件身份和元数据,避免整份加载大文件。
func mutateFile(ctx context.Context, path, mode string, expected *string, change func([]byte, bool) ([]byte, string, error)) (string, error) {
	full, err := resolveWritePath(ctx, path)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if mode != "edit" && mode != "overwrite" && expected == nil {
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return "", fmt.Errorf("建目录失败: %w", err)
		}
	}
	dir, err := resolveRealPath(filepath.Dir(full))
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, filepath.Base(full))
	mu := mutationLock(target)
	mu.Lock()
	defer mu.Unlock()
	if err := checkMutationPath(ctx, full, dir); err != nil {
		return "", err
	}
	info, err := os.Lstat(target)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	exists := err == nil
	if exists && mode == "create" {
		return "", fmt.Errorf("%s 已存在,mode=create 拒绝覆盖", path)
	}
	if !exists && (mode == "overwrite" || mode == "edit" || expected != nil) {
		return "", fmt.Errorf("%s 不存在,无法修改已有文件", path)
	}
	perm := os.FileMode(0o644)
	var orig []byte
	if exists {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s 不是普通文件", path)
		}
		perm = info.Mode().Perm()
		if perm&0o222 == 0 {
			return "", fmt.Errorf("%s 是只读文件,拒绝覆盖", path)
		}
		if mode == "edit" || expected != nil {
			if info.Size() > editMaxBytes {
				return "", fmt.Errorf("文件超过 2MB,无法编辑或校验版本")
			}
			orig, err = readMutationBytes(target)
			if err != nil {
				return "", err
			}
			if expected != nil && *expected != fileVersion(orig) {
				return "", fmt.Errorf("%s 版本冲突,未写入;请重新 read 后再修改", path)
			}
		}
	}
	data, msg, err := change(orig, exists)
	if err != nil {
		return "", err
	}
	err = stageFile(target, data, perm, func(tmp string) error {
		if err := checkMutationPath(ctx, full, dir); err != nil {
			return err
		}
		if !exists {
			// 以硬链接发布已落盘的临时文件:目标被外部进程抢建时原子失败,绝不覆盖。
			if err := os.Link(tmp, target); err != nil {
				return err
			}
			// 目标已完整发布,不能因临时链接清理失败而误报写入失败。
			_ = os.Remove(tmp)
			return nil
		}
		current, err := os.Lstat(target)
		if err != nil || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) || current.Mode() != info.Mode() {
			return fmt.Errorf("文件或权限已变化,请重新 read")
		}
		if orig != nil {
			now, err := readMutationBytes(target)
			if err != nil {
				return err
			}
			if !bytes.Equal(now, orig) {
				return fmt.Errorf("文件内容已变化,请重新 read")
			}
		}
		return os.Rename(tmp, target)
	})
	if err != nil {
		return "", fmt.Errorf("%s 写入失败: %w", path, err)
	}
	noteChangedFile(ctx, full)
	forgetReadPath(ctx, full)
	return msg + " version=" + fileVersion(data), nil
}

func checkMutationPath(ctx context.Context, full, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := resolveWritePath(ctx, full); err != nil {
		return err
	}
	if current, err := resolveRealPath(filepath.Dir(full)); err != nil || current != dir {
		return fmt.Errorf("文件所在目录已变化,拒绝写入")
	}
	return nil
}

func readMutationBytes(full string) ([]byte, error) {
	f, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, editMaxBytes+1))
	if len(data) > editMaxBytes {
		return nil, fmt.Errorf("文件超过 2MB")
	}
	return data, err
}
