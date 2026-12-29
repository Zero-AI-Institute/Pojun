package main

import (
	"errors"
	"fmt"
	"syscall"
	"testing"
	"time"

	"github.com/chu0119/pojun/server"
)

func TestIsTransientDBStartupError(t *testing.T) {
	cases := []struct {
		err   error
		want  bool
		label string
	}{
		{fmt.Errorf("ping postgres: %w", syscall.ECONNREFUSED), true, "connection refused"},
		{errors.New("dial tcp 127.0.0.1:5432: connect: connection refused"), true, "refused text"},
		{errors.New("failed to connect to `host=127.0.0.1`: server error (FATAL: the database system is starting up)"), true, "pg starting"},
		{errors.New("read tcp: i/o timeout"), true, "timeout"},
		{errors.New("no such host"), true, "dns"},
		{errors.New(`ping postgres: failed to connect: password authentication failed for user "pojun"`), false, "auth"},
		{errors.New("apply schema: syntax error at or near"), false, "schema"},
		{errors.New("role \"pojun\" does not exist"), false, "role missing"},
		{nil, false, "nil"},
	}
	for _, c := range cases {
		if got := isTransientDBStartupError(c.err); got != c.want {
			t.Errorf("%s: got %v want %v (%v)", c.label, got, c.want, c.err)
		}
	}
}

func TestRetryOpenManagerWaitsTransientThenSucceeds(t *testing.T) {
	now := time.Unix(1000, 0)
	var sleeps []time.Duration
	calls := 0
	bad := fmt.Errorf("ping: %w", syscall.ECONNREFUSED)
	mgr, err := retryOpenManager(20*time.Second,
		func() (*server.Manager, error) {
			calls++
			if calls < 3 {
				return nil, bad
			}
			return &server.Manager{}, nil
		},
		func(d time.Duration) { sleeps = append(sleeps, d); now = now.Add(d) },
		func() time.Time { return now })
	if err != nil || mgr == nil {
		t.Fatalf("expected success after retry, got mgr=%v err=%v", mgr, err)
	}
	if calls != 3 || len(sleeps) != 2 {
		t.Fatalf("calls=%d sleeps=%v", calls, sleeps)
	}
	if sleeps[0] != 2*time.Second || sleeps[1] != 3*time.Second {
		t.Fatalf("backoff sleep = %v, want [2s 3s]", sleeps)
	}
}

func TestRetryOpenManagerFailsFastAndTimesOut(t *testing.T) {
	now := time.Unix(1000, 0)
	// 永久错误不重试。
	calls := 0
	if _, err := retryOpenManager(time.Minute,
		func() (*server.Manager, error) {
			calls++
			return nil, errors.New("password authentication failed")
		},
		func(d time.Duration) { now = now.Add(d) },
		func() time.Time { return now }); err == nil || calls != 1 {
		t.Fatalf("permanent error should fail fast: calls=%d err=%v", calls, err)
	}
	// 持续临时错误到 deadline 返回最后一次错误。
	calls = 0
	now = time.Unix(1000, 0)
	_, err := retryOpenManager(5*time.Second,
		func() (*server.Manager, error) {
			calls++
			return nil, fmt.Errorf("dial tcp: %w", syscall.ECONNREFUSED)
		},
		func(d time.Duration) { now = now.Add(d) },
		func() time.Time { return now })
	if err == nil || calls < 2 {
		t.Fatalf("expected timeout error after retries: calls=%d err=%v", calls, err)
	}
	if got := now.Sub(time.Unix(1000, 0)); got < 5*time.Second {
		t.Fatalf("should wait until deadline, waited %v", got)
	}
}
