package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain acquires a PostgreSQL advisory lock (7337741002) for the entire
// db test suite. Packages agent and server hold the same lock, so parallel
// `go test ./...` runs serialize across packages on the shared dev DB and
// avoid cross-package cleanup races (e.g. DELETE FROM assets WHERE id > X
// from one package deleting assets created by another).
func TestMain(m *testing.M) {
	// 工程审查 PJ-001：测试进程内把 POJUN_TEST_PG_DSN 提升为 POJUN_PG_DSN，
	// 让 NewManager 等走运行时 DSN() 链的测试路径也指向测试库。
	if test := os.Getenv("POJUN_TEST_PG_DSN"); test != "" {
		_ = os.Setenv("POJUN_PG_DSN", test)
	} else if os.Getenv("POJUN_PG_DSN") == "" {
		// 两个 env 都没设：置屏蔽哨兵，禁止测试经 config.json 静默连业务库，
		// 让 DB 依赖测试按各自既定语义显式报错（错误文案指向 POJUN_TEST_PG_DSN）。
		_ = os.Setenv("POJUN_TEST_NO_CONFIG_DSN", "1")
	}
	dsn, _, err := TestDSN()
	if err != nil {
		// No DB configured — tests that need PG will skip themselves.
		os.Exit(m.Run())
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil || conn.Ping() != nil {
		os.Exit(m.Run())
	}
	if _, err := conn.Exec(`SELECT pg_advisory_lock(7337741002)`); err != nil {
		_ = conn.Close()
		os.Exit(m.Run())
	}
	code := m.Run()
	// defer + os.Exit(m.Run()) 并用时 defer 永不执行（工程审查 PJ-004）：
	// 显式解锁并关闭连接，不再依赖进程退出让 PostgreSQL 回收会话锁。
	_, _ = conn.Exec(`SELECT pg_advisory_unlock(7337741002)`)
	_ = conn.Close()
	os.Exit(code)
}
