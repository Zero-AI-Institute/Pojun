package server

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// API 响应统一压缩与 ETag（v0.12.85）。
//
// 以前只有 /api/tasks 走 writeJSONGzip，其余 writeJSON 全部原始输出：
// findings/intents/intent-assets 动辄几百 KB，轮询页面（任务列表 10s、会话 5s）
// 每次完整重传。这里在 /api/ 出口统一处理 JSON 响应：
//   - 大于阈值且客户端接受 gzip 时压缩（文本/流式响应不碰）；
//   - GET 200 JSON 计算弱 ETag，客户端带 If-None-Match 命中直接 304（body 为空）；
//   - SSE(text/event-stream)、二进制/下载、已有 Content-Encoding 的响应原样透传；
//   - Flush/Hijack/Unwrap 透传，保留流式能力。
//
// securityHeaders 仍写 Cache-Control: no-store（认证响应不落浏览器缓存）；ETag
// 由前端 api.ts 内存缓存发送 If-None-Match 使用，不依赖浏览器 HTTP 缓存。

const (
	apiCompressMinBytes = 1024
	// 单响应缓冲上限：超过后放弃压缩/ETag 改为流式透传，避免大响应占内存。
	apiCompressMaxBuffer = 16 << 20
)

// addVaryHeader 幂等追加 Vary token。
func addVaryHeader(h http.Header, token string) {
	for _, line := range h.Values("Vary") {
		for _, part := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	if existing := strings.Join(h.Values("Vary"), ", "); existing != "" {
		h.Set("Vary", existing+", "+token)
	} else {
		h.Set("Vary", token)
	}
}

func isJSONContentType(ct string) bool {
	mt := strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}

// isCompressibleAPIResponse 判定 API 响应是否走缓冲压缩/ETag：JSON、Markdown/纯文本
// 等文本；带 Content-Disposition 的下载与 SSE/二进制不在此列。h 须在 WriteHeader 前已就绪。
func isCompressibleAPIResponse(h http.Header) bool {
	if h.Get("Content-Disposition") != "" {
		return false
	}
	mt := strings.ToLower(strings.TrimSpace(strings.SplitN(h.Get("Content-Type"), ";", 2)[0]))
	switch mt {
	case "application/json", "application/xml", "text/xml",
		"text/plain", "text/markdown", "text/csv", "text/html", "text/x-markdown":
		return true
	}
	return strings.HasSuffix(mt, "+json") || strings.HasSuffix(mt, "+xml")
}

// weakETagForBody 返回弱 ETag：压缩/明文表示语义等价，弱校验器足够做 If-None-Match。
func weakETagForBody(body []byte) string {
	sum := sha256.Sum256(body)
	return `W/"` + hex.EncodeToString(sum[:16]) + `"`
}

func etagMatchesIfNoneMatch(header, etag string) bool {
	if strings.TrimSpace(header) == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		t := strings.TrimSpace(part)
		if t == "*" {
			return true
		}
		if strings.TrimPrefix(t, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}
	return false
}

// apiCompressWriter 缓冲/决定压缩与 ETag 的 ResponseWriter。
type apiCompressWriter struct {
	http.ResponseWriter
	r *http.Request

	status      int
	wroteHeader bool
	sent        bool
	pass        bool
	buf         bytes.Buffer
}

func (w *apiCompressWriter) shouldBuffer() bool {
	if w.r.Method == http.MethodHead {
		return false
	}
	if w.r.Header.Get("Range") != "" {
		return false
	}
	h := w.Header()
	if h.Get("Content-Encoding") != "" {
		return false
	}
	if !isCompressibleAPIResponse(h) {
		return false
	}
	return w.status >= 200 && w.status != http.StatusNoContent && w.status != http.StatusNotModified
}

func (w *apiCompressWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = code
	if w.shouldBuffer() {
		return // 延迟到底层，等响应结束/超阈值后再决定压缩与 304
	}
	w.pass = true
	w.sent = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *apiCompressWriter) startPassThrough() {
	if w.pass {
		return
	}
	w.pass = true
	if !w.sent {
		w.sent = true
		w.ResponseWriter.WriteHeader(w.status)
	}
	if w.buf.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.buf.Bytes())
		w.buf.Reset()
	}
}

func (w *apiCompressWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.pass {
		return w.ResponseWriter.Write(p)
	}
	if w.buf.Len()+len(p) > apiCompressMaxBuffer {
		// 超大响应：放弃缓冲，把已缓冲部分和当前数据直接写出去。
		w.startPassThrough()
		return w.ResponseWriter.Write(p)
	}
	return w.buf.Write(p)
}

func (w *apiCompressWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if !w.pass {
		// JSON 响应被显式 Flush（流式）时不再压缩，保持逐块送达。
		w.startPassThrough()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *apiCompressWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
		w.pass = true
	}
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("当前 ResponseWriter 不支持 Hijack")
	}
	return h.Hijack()
}

func (w *apiCompressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// finish 在 handler 返回后落盘缓冲的响应（ETag/304/压缩/明文）。
func (w *apiCompressWriter) finish() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.pass {
		return
	}
	body := w.buf.Bytes()
	h := w.Header()
	status := w.status

	if len(body) >= apiCompressMinBytes {
		// 同一 ETag/内容可能以 gzip 或明文返回，缓存与中间层必须按 AE 区分。
		addVaryHeader(h, "Accept-Encoding")
	}
	if w.r.Method == http.MethodGet && status == http.StatusOK {
		etag := weakETagForBody(body)
		h.Set("ETag", etag)
		if etagMatchesIfNoneMatch(w.r.Header.Get("If-None-Match"), etag) {
			// 304 不带 body；保留 ETag/Vary/安全头。若有 handler 预设的 Content-Length
			// 必须移除，避免客户端按长度等待并不存在的 body。
			h.Del("Content-Length")
			w.sent = true
			w.ResponseWriter.WriteHeader(http.StatusNotModified)
			return
		}
	}
	if len(body) >= apiCompressMinBytes && acceptsGzip(w.r) {
		h.Del("Content-Length")
		h.Set("Content-Encoding", "gzip")
		w.sent = true
		w.ResponseWriter.WriteHeader(status)
		zw := gzip.NewWriter(w.ResponseWriter)
		_, _ = zw.Write(body)
		_ = zw.Close()
		return
	}
	// 未压缩：若 handler 设了 Content-Length 保持不变；否则让 net/http 自行处理。
	w.sent = true
	w.ResponseWriter.WriteHeader(status)
	if len(body) > 0 {
		_, _ = w.ResponseWriter.Write(body)
	}
}

// acceptsGzip 按 Accept-Encoding 的 q 值判定客户端是否接受 gzip
// （gzip;q=0 / *;q=0 表示显式拒绝）。
func acceptsGzip(r *http.Request) bool {
	gzipQ := -1.0
	wildQ := -1.0
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		fields := strings.Split(part, ";")
		coding := strings.ToLower(strings.TrimSpace(fields[0]))
		if coding != "gzip" && coding != "*" {
			continue
		}
		q := 1.0
		for _, p := range fields[1:] {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				} else {
					q = 0
				}
			}
		}
		if coding == "gzip" {
			gzipQ = q
		} else {
			wildQ = q
		}
	}
	if gzipQ >= 0 {
		return gzipQ > 0
	}
	return wildQ > 0
}

// withAPICompression 包住 /api/ 入口：统一 JSON 压缩与 GET ETag/304。
func withAPICompression(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cw := &apiCompressWriter{ResponseWriter: w, r: r, status: http.StatusOK}
		defer cw.finish()
		next.ServeHTTP(cw, r)
	})
}
