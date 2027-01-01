package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func loopPath(id string) (string, error) {
	dir, e := settingsDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(dir, "loop", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id)))), nil
}
func writeLoop(id string, data []byte) error {
	p, e := loopPath(id)
	if e != nil {
		return e
	}
	if data == nil {
		e = os.Remove(p)
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		return e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	return atomicWriteFile(p, data, 0600)
}
func (a *App) restoreLoop(req *StreamRequest) {
	if !req.LoopMode || req.LoopTask == "" || req.LoopOriginal == "" && req.LoopCheckpoint == "" {
		return
	}
	p, e := loopPath(req.ConvId)
	if e != nil {
		return
	}
	data, e := os.ReadFile(p)
	if e != nil {
		return
	}
	var saved, current struct {
		Task          string
		Round, Tokens int
	}
	_ = json.Unmarshal([]byte(req.LoopCheckpoint), &current)
	if json.Unmarshal(data, &saved) == nil && saved.Task == req.LoopTask && saved.Round >= current.Round && saved.Tokens >= current.Tokens {
		req.LoopCheckpoint = string(data)
	}
}
