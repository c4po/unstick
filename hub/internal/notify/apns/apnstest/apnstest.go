// Package apnstest is a stand-in for Apple's push servers, for tests only: an in-process HTTPS server that speaks HTTP/2 (so the
// real channel's TLS and HTTP/2 code is what runs), records every notification it is sent and answers as the test says.
//
// It has its own certificate. The channel under test is told to trust it through apns.WithRootCAs; production has no such switch.
// It does not import package apns, so that package's own tests can use it.
package apnstest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// What the fake expects of the provider; Env hands the same values to the hub's configuration.
const (
	KeyID  = "KEY1234567"
	TeamID = "TEAM123456"
	Topic  = "com.bonesoul.unstick"
)

// Request is one notification the fake received.
type Request struct {
	Token   string // the device token from the path
	Header  http.Header
	Payload map[string]any // the decoded JSON body
	Raw     string         // the body as sent
	Proto   string         // "HTTP/2.0" when the client really spoke HTTP/2
	JWT     string         // the provider token, without the "bearer " prefix
	Conn    int            // which connection (1, 2, ...) it arrived on
}

// Response is what the fake answers.
type Response struct {
	Status int    // 0 = 200
	Reason string // sent as {"reason": ...} when not empty
}

// Fake is the stand-in server.
type Fake struct {
	srv *httptest.Server
	key *ecdsa.PrivateKey
	pem string

	mu       sync.Mutex
	received []Request
	respond  func(token string) Response
	conns    int
	connNo   map[string]int
}

// New starts a fake. It is shut down when the test ends.
func New(t testing.TB) *Fake {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	f := &Fake{key: key, pem: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), connNo: map[string]int{}}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.handle))
	f.srv.EnableHTTP2 = true
	f.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // a client that rejects the certificate is a normal event here
	f.srv.Config.ConnState = func(c net.Conn, s http.ConnState) {
		if s == http.StateNew {
			f.mu.Lock()
			f.conns++
			f.connNo[c.RemoteAddr().String()] = f.conns
			f.mu.Unlock()
		}
	}
	f.srv.StartTLS()
	t.Cleanup(f.Close)
	return f
}

// Close shuts the fake down (the test cleanup does it too).
func (f *Fake) Close() { f.srv.Close() }

// URL is the address to give the hub as APNS_HOST_OVERRIDE.
func (f *Fake) URL() string { return f.srv.URL }

// RootCAs trusts the fake's certificate and nothing else.
func (f *Fake) RootCAs() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(f.srv.Certificate())
	return pool
}

// PublicKey is what a provider token has to verify against.
func (f *Fake) PublicKey() *ecdsa.PublicKey { return &f.key.PublicKey }

// Env is the APNs part of the hub's environment that points the hub at this fake.
func (f *Fake) Env() map[string]string {
	return map[string]string{
		"APNS_KEY_P8": f.pem, "APNS_KEY_ID": KeyID, "APNS_TEAM_ID": TeamID, "APNS_TOPIC": Topic, "APNS_HOST_OVERRIDE": f.srv.URL,
	}
}

// Respond sets how the fake answers from now on (nil: always 200). fn runs inside the request, so it may block.
func (f *Fake) Respond(fn func(token string) Response) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.respond = fn
}

// Always answers every request with r.
func (f *Fake) Always(r Response) { f.Respond(func(string) Response { return r }) }

// Received returns a copy of everything received so far.
func (f *Fake) Received() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.received...)
}

// Count is how many notifications arrived.
func (f *Fake) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.received)
}

// Reset forgets what was received (not the connections).
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.received = nil
}

// Connections is how many connections the clients have opened.
func (f *Fake) Connections() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns
}

// DropConnections closes every open connection, as a network failure or a restart of Apple's side would.
func (f *Fake) DropConnections() { f.srv.CloseClientConnections() }

// Wait blocks until at least n notifications arrived (and fails the test after a few seconds), then returns them all.
func (f *Fake) Wait(t testing.TB, n int) []Request {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.Count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("apnstest: %d notification(s) arrived, waiting for %d", f.Count(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return f.Received()
}

func (f *Fake) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	jwt := strings.TrimPrefix(r.Header.Get("Authorization"), "bearer ")
	req := Request{Token: r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], Header: r.Header.Clone(), Raw: string(raw), Proto: r.Proto, JWT: jwt}
	_ = json.Unmarshal(raw, &req.Payload)
	f.mu.Lock()
	req.Conn = f.connNo[r.RemoteAddr]
	respond := f.respond
	f.mu.Unlock()

	// Like Apple: a provider token that is not signed by the registered key, or does not name the registered key and team, is refused.
	resp := Response{Status: http.StatusForbidden, Reason: "InvalidProviderToken"}
	if f.validJWT(jwt) {
		resp = Response{Status: http.StatusOK}
		if respond != nil {
			resp = respond(req.Token)
		}
	}
	f.mu.Lock()
	f.received = append(f.received, req)
	f.mu.Unlock()
	if resp.Status == 0 {
		resp.Status = http.StatusOK
	}
	if resp.Reason != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.Status)
		b, _ := json.Marshal(map[string]string{"reason": resp.Reason})
		_, _ = w.Write(b)
		return
	}
	w.WriteHeader(resp.Status)
}

// validJWT checks an ES256 token the way Apple does: header, claims and the 64-byte r||s signature.
func (f *Fake) validJWT(tok string) bool {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	var head struct{ Alg, Kid string }
	var claims struct {
		Iss string
		Iat int64
	}
	dec := func(s string, v any) bool {
		b, err := base64.RawURLEncoding.DecodeString(s)
		return err == nil && json.Unmarshal(b, v) == nil
	}
	if !dec(parts[0], &head) || !dec(parts[1], &claims) || head.Alg != "ES256" || head.Kid != KeyID || claims.Iss != TeamID || claims.Iat == 0 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return ecdsa.Verify(&f.key.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
}
