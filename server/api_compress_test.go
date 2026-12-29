package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func readGzipBody(t *testing.T, body []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	return string(out)
}

func TestAPICompressionGzipAndETag(t *testing.T) {
	payload := `{"items":"` + strings.Repeat("abcdefghij", 300) + `"}`
	handler := withAPICompression(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, payload)
	}))

	// 1) gzip 请求 → 压缩 + ETag + Vary
	r := httptest.NewRequest(http.MethodGet, "/api/exploration/findings", nil)
	r.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Fatalf("status=%d", rec.Code)
	}
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("large JSON must be gzip compressed, header=%q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("Vary missing Accept-Encoding: %q", rec.Header().Get("Vary"))
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("GET JSON must carry ETag")
	}
	if got := readGzipBody(t, rec.Body.Bytes()); got != payload {
		t.Fatalf("gzip body mismatch: got %d bytes", len(got))
	}

	// 2) If-None-Match 命中 → 304，无 body，仍带 ETag
	r2 := httptest.NewRequest(http.MethodGet, "/api/exploration/findings", nil)
	r2.Header.Set("Accept-Encoding", "gzip")
	r2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("matching ETag status=%d want 304", rec2.Code)
	}
	if rec2.Body.Len() != 0 {
		t.Fatalf("304 must have empty body, got %d bytes", rec2.Body.Len())
	}
	if rec2.Header().Get("ETag") != etag {
		t.Fatalf("304 ETag=%q want %q", rec2.Header().Get("ETag"), etag)
	}

	// 3) 不接受 gzip：明文 + Vary + 同 ETag（弱 ETag 语义等价）
	r3 := httptest.NewRequest(http.MethodGet, "/api/exploration/findings", nil)
	r3.Header.Set("Accept-Encoding", "gzip;q=0")
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, r3)
	if rec3.Header().Get("Content-Encoding") != "" {
		t.Fatalf("gzip;q=0 must not compress")
	}
	if rec3.Body.String() != payload {
		t.Fatal("plain body mismatch")
	}
	if rec3.Header().Get("ETag") != etag {
		t.Fatal("weak ETag must not depend on content coding")
	}
	if !strings.Contains(rec3.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("plain large response must Vary: %q", rec3.Header().Get("Vary"))
	}

	// 4) 条件请求但内容变化 → 200 新 ETag
	changed := withAPICompression(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload+` `)
	}))
	r4 := httptest.NewRequest(http.MethodGet, "/api/exploration/findings", nil)
	r4.Header.Set("If-None-Match", etag)
	rec4 := httptest.NewRecorder()
	changed.ServeHTTP(rec4, r4)
	if rec4.Code != 200 || rec4.Header().Get("ETag") == etag {
		t.Fatalf("changed payload must return 200 with new ETag: code=%d etag=%q", rec4.Code, rec4.Header().Get("ETag"))
	}
}

func TestAPICompressionSkipsSSEAndBinary(t *testing.T) {
	sse := withAPICompression(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f, ok := w.(http.Flusher)
		if !ok {
			t.Error("wrapped writer must implement http.Flusher")
			return
		}
		_, _ = io.WriteString(w, "id: 1\ndata: "+strings.Repeat("x", 2048)+"\n\n")
		f.Flush()
	}))
	r := httptest.NewRequest(http.MethodGet, "/api/exploration/activity/stream", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	sse.ServeHTTP(rec, r)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("SSE must not be compressed: %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Body.String(), "id: 1") {
		t.Fatalf("SSE body lost: %q", rec.Body.String())
	}

	bin := withAPICompression(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte{0x01, 0x02, 0x03, 0x04}, 1024))
	}))
	r2 := httptest.NewRequest(http.MethodGet, "/api/sync/file", nil)
	r2.Header.Set("Accept-Encoding", "gzip")
	rec2 := httptest.NewRecorder()
	bin.ServeHTTP(rec2, r2)
	if rec2.Header().Get("Content-Encoding") != "" {
		t.Fatal("binary response must not be compressed")
	}
	if rec2.Body.Len() != 4096 {
		t.Fatalf("binary body len=%d", rec2.Body.Len())
	}
}

func TestAPICompressionSmallJSONPlain(t *testing.T) {
	h := withAPICompression(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	r := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("small JSON should stay plain")
	}
	if rec.Body.String() != `{"ok":true}` { // 公开版 writeJSON 不追加换行
		t.Fatalf("body=%q", rec.Body.String())
	}
	if rec.Header().Get("ETag") == "" {
		t.Fatal("small GET JSON should still carry ETag")
	}
}
