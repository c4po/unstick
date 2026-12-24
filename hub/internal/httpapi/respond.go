package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/c4po/unstick/hub/internal/herr"
)

const maxBody = 65_536

// send writes a JSON response. Encoding never escapes <, > or & (the clients are not browsers and the text is shown verbatim).
func send(w http.ResponseWriter, status int, body any, extra map[string]string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		status = 500
		buf.Reset()
		buf.WriteString(`{"error":{"code":"internal","message":"internal error"}}`)
	}
	b := bytes.TrimRight(buf.Bytes(), "\n")
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	for k, v := range extra {
		h.Set(k, v)
	}
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// sendError renders a *herr.Error the way the wire format wants it.
func sendError(w http.ResponseWriter, e *herr.Error) {
	extra := map[string]string{}
	if e.RetryAfter > 0 {
		extra["Retry-After"] = strconv.Itoa(e.RetryAfter)
	}
	if e.Status == 401 {
		extra["WWW-Authenticate"] = `Basic realm="unstick"`
	}
	inner := map[string]any{"code": e.Code, "message": e.Message}
	if e.Interval > 0 {
		inner["interval"] = e.Interval
	}
	body := map[string]any{"error": inner}
	if e.State != nil {
		body["state"] = e.State
	}
	send(w, e.Status, body, extra)
}

// readJSON reads a request body: nothing or `null` is an empty object; anything over 64 KiB is 413; invalid JSON is 400.
// The value can be any JSON type, exactly as the client sent it.
func readJSON(r *http.Request) (any, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, herr.New(400, "invalid_json", "body could not be read")
	}
	if len(b) > maxBody {
		return nil, herr.New(413, "too_large", "request body too large")
	}
	if len(b) == 0 {
		return map[string]any{}, nil
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, herr.New(400, "invalid_json", "body is not valid JSON")
	}
	if v == nil {
		return map[string]any{}, nil
	}
	return v, nil
}

// readObject is readJSON for handlers that read fields: anything that is not an object reads as an object with no fields
// (what property access on a non-object gave in the reference implementation), so the usual "x is required" error follows.
func readObject(r *http.Request) (map[string]any, error) {
	v, err := readJSON(r)
	if err != nil {
		return nil, err
	}
	m, _ := v.(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// clientIP is the address used for rate limiting. Behind `hops` reverse proxies we run, it is the X-Forwarded-For entry `hops`
// places from the right: the last one WE wrote; everything to its left was supplied by the client and can be forged.
func clientIP(r *http.Request, hops int) string {
	if hops > 0 {
		var parts []string
		for _, p := range strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) >= hops {
			return parts[len(parts)-hops]
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}

// jsParseInt mimics Number.parseInt(s, 10) || 0 : leading integer, anything else is 0.
func jsParseInt(s string) int {
	s = strings.TrimSpace(s)
	end := 0
	for i, c := range s {
		if (c == '-' || c == '+') && i == 0 {
			end = i + 1
			continue
		}
		if c < '0' || c > '9' {
			break
		}
		end = i + 1
	}
	n, err := strconv.Atoi(s[:end])
	if err != nil {
		return 0
	}
	return n
}

func asHerr(err error) *herr.Error {
	var he *herr.Error
	if errors.As(err, &he) {
		return he
	}
	return nil
}
