package server

import (
	"database/sql"
	"os"
	"testing"

	"github.com/chu0119/pojun/db"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain acquires a PostgreSQL advisory lock (7337741002) for the entire
// server test suite so cross-package DELETE cleanup races with db/agent
// packages are avoided when running `go test ./...`.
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
	// 测试进程不启动漏洞情报同步 / nuclei 模板树：否则每个 NewManager 都会在
	// 临时目录里克隆一份 1.4 万文件的模板树，清理不及就堆积成 GB 级垃圾。
	vulnSyncDisabled = true
	// 测试进程不自动探测视觉能力：保存配置本该后台发真实图片请求，测试里既慢
	// 又依赖外网。需要探测语义的用例直接调纯函数（visionProbeNeeded 等）。
	_ = os.Setenv("POJUN_VISION_AUTOPROBE", "0")
	dsn, _, err := db.TestDSN()
	if err != nil {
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
