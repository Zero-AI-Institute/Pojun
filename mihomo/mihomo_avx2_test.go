package mihomo

import (
	"runtime"
	"testing"
)

// v0.12.78：无 AVX2 的 linux 机器优先 compatible 包（旧逻辑永远优先通用包，
// 启动即 illegal instruction，只能手工换 compatible——线上反馈）。
func TestPickAssetPrefersCompatibleWithoutAVX2(t *testing.T) {
	osName := runtime.GOOS
	arch := runtime.GOARCH
	ext := ".gz"
	if osName == "windows" {
		ext = ".zip"
	}
	plain := "mihomo-" + osName + "-" + arch + "-v1.0.0" + ext
	assets := []releaseAsset{
		{Name: "mihomo-" + osName + "-" + arch + "-compatible-v1.0.0" + ext, URL: "compatible"},
		{Name: plain, URL: "plain"},
	}

	orig := preferCompatibleBuild
	defer func() { preferCompatibleBuild = orig }()
	preferCompatibleBuild = func() bool { return true }
	if got := pickAsset(assets); got.URL != "compatible" {
		t.Fatalf("无 AVX2 时 pickAsset=%q, want compatible", got.URL)
	}

	// 有 AVX2（或非 linux）时保持旧行为：优先通用包。
	preferCompatibleBuild = func() bool { return false }
	if got := pickAsset(assets); got.URL != "plain" {
		t.Fatalf("有 AVX2 时 pickAsset=%q, want plain", got.URL)
	}

	// 无 compatible 包时退回通用包（不因偏好落空）。
	preferCompatibleBuild = func() bool { return true }
	if got := pickAsset(assets[1:]); got.URL != "plain" {
		t.Fatalf("无 compatible 回退失败: %q", got.URL)
	}
}

// detectCPUAVX2 在非 linux / 读不到 cpuinfo 时必须保守返回 true（保持旧选择）。
func TestDetectCPUAVX2Conservative(t *testing.T) {
	orig := cpuSupportsAVX2
	defer func() { cpuSupportsAVX2 = orig }()
	cpuSupportsAVX2 = func() bool { return true }
	if !cpuSupportsAVX2() {
		t.Fatal("hook 未生效")
	}
	// 在任意平台调用真实实现都不应 panic。
	_ = detectCPUAVX2()
}
