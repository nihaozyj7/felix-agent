
package main

import (
	"runtime"
	"strings"
	"testing"
)

func TestDpapiRoundTrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI 仅 Windows")
	}
	secret := "sk-test-abc123"
	enc, err := dpapiEncrypt(secret)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if enc == secret || enc == "" {
		t.Fatal("加密结果不应是明文")
	}
	dec, err := dpapiDecrypt(enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if dec != secret {
		t.Fatalf("往返不一致: got %q", dec)
	}
	if e, _ := dpapiEncrypt(""); e != "" {
		t.Fatal("空值加密应为空")
	}
	if !strings.HasPrefix("enc:v1:"+enc, secretPrefix) {
		t.Fatal("前缀格式错误")
	}
}
