package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPostgresDSNNoConfigFallback（工程审查 PJ-001 回归钉）：TestPostgresDSN 只认
// POJUN_TEST_PG_DSN / POJUN_PG_DSN，绝不回退到 config.json——否则测试会静默连上
// 运行时业务库。
func TestPostgresDSNNoConfigFallback(t *testing.T) {
	t.Setenv("POJUN_TEST_PG_DSN", "postgres://t/x")
	if got, src, err := TestPostgresDSN(); err != nil || got != "postgres://t/x" || src != "环境变量 POJUN_TEST_PG_DSN" {
		t.Fatalf("POJUN_TEST_PG_DSN 应最高优先：got=%q src=%q err=%v", got, src, err)
	}
	// 两个 env 都清空后必须报错——即使 CWD 存在可解析的 config.json。
	t.Setenv("POJUN_TEST_PG_DSN", "")
	t.Setenv("POJUN_PG_DSN", "")
	if _, src, err := TestPostgresDSN(); err == nil {
		t.Fatalf("无 env 时必须报错，却返回了来源 %q（测试回退到了非环境变量来源）", src)
	}
	// 运行时链路的哨兵（TestMain 在两个 env 全无时置位）：PostgresDSN 必须拒绝
	// config.json，让 NewManager 系测试也显式报错而不是静默连业务库。
	t.Setenv("POJUN_TEST_NO_CONFIG_DSN", "1")
	if _, _, err := PostgresDSN(); err == nil || !strings.Contains(err.Error(), "PJ-001") {
		t.Fatalf("哨兵应拒绝 config.json 回退：err=%v", err)
	}
}

func TestPostgresDSNPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"database":{"host":"10.1.2.3","port":6000,"user":"u","password":"p","dbname":"d","sslmode":"require"}}`), 0o644)
	t.Setenv("POJUN_CONFIG", cfgPath)

	// no env DSN → built from config file fields
	t.Setenv("POJUN_PG_DSN", "")
	got, _, err := PostgresDSN()
	want := "postgres://u:p@10.1.2.3:6000/d?sslmode=require"
	if err != nil || got != want {
		t.Fatalf("from file: got %q err %v want %q", got, err, want)
	}

	// env wins over config file
	t.Setenv("POJUN_PG_DSN", "postgres://envwins/x")
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://envwins/x" {
		t.Fatalf("env should win, got %q err %v", got, err)
	}

	// no env, no file → error (no built-in default)
	t.Setenv("POJUN_PG_DSN", "")
	t.Setenv("POJUN_CONFIG", filepath.Join(dir, "nope.json"))
	if got, _, err := PostgresDSN(); err == nil {
		t.Fatalf("missing config should error, got %q", got)
	}

	// full dsn in config file is used verbatim
	os.WriteFile(cfgPath, []byte(`{"database":{"dsn":"postgres://full/dsn"}}`), 0o644)
	t.Setenv("POJUN_CONFIG", cfgPath)
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://full/dsn" {
		t.Fatalf("file dsn verbatim, got %q err %v", got, err)
	}
}
