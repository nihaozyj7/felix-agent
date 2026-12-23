//go:build !windows

package main

import (
	"errors"
	"felix/agent"
)

func captureLoopWindow(string) (agent.VisionImage, error) {
	return agent.VisionImage{}, errors.New("仅支持 Windows 窗口截图")
}
