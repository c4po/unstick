// Package ids holds the hub's identifier, secret and hashing helpers: Crockford base32 ids, hub ids with a check
// character, agent keys and device credentials, binding codes, the canonical JSON the payload hash is computed over,
// and the ISO timestamp format of the wire protocol.
//
// Everything here is a port of the Node hub's util.mjs and must keep producing the same bytes (the canonical JSON and
// therefore the payload hash are compared with values a Node hub computed).
package ids

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/c4po/unstick/hub/internal/jsre"
	"github.com/c4po/unstick/hub/internal/model"
)

// SHA256Hex is the lower-case hex SHA-256 of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SafeEqual compares two strings in constant time (different lengths are simply unequal).
func SafeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("ids: no randomness available: " + err.Error()) // crypto/rand does not fail on supported platforms
	}
	return b
}

// ───────────────────────── identifiers ─────────────────────────

// b32 is the Crockford alphabet: no I, L, O, U — nothing easy to misread when typed from a phone screen.
const b32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// Base32 encodes bytes with the Crockford alphabet, most significant bits first, no padding. A trailing partial group
// is zero-padded on the right (so 16 bytes give 26 characters and 12 bytes give 20).
func Base32(buf []byte) string {
	var out strings.Builder
	var value uint32
	bits := 0
	for _, by := range buf {
		value = (value << 8) | uint32(by)
		bits += 8
		for bits >= 5 {
			out.WriteByte(b32[(value>>(bits-5))&31])
			bits -= 5
		}
		value &= (1 << bits) - 1 // keep only the bits not yet emitted
	}
	if bits > 0 {
		out.WriteByte(b32[(value<<(5-bits))&31])
	}
	return out.String()
}

// NewAskID is "ask_" + 128 random bits (26 base32 characters). Never time-based.
func NewAskID() string { return "ask_" + Base32(randomBytes(16)) }

// NewID is prefix + "_" + 96 random bits (20 base32 characters), e.g. usr_, key_, dev_.
func NewID(prefix string) string { return prefix + "_" + Base32(randomBytes(12)) }

// NewNonce is 128 random bits, base64url without padding.
func NewNonce() string { return base64.RawURLEncoding.EncodeToString(randomBytes(16)) }

func checkChar(body string) byte {
	sum := 0
	for i := 0; i < len(body); i++ {
		sum += strings.IndexByte(b32, body[i]) * (i + 1)
	}
	return b32[sum%32]
}

// NewHubID is 10 random base32 characters (50 bits, routing only — NOT a secret) plus one check character.
// Stored without dashes.
func NewHubID() string {
	body := Base32(randomBytes(7))[:10]
	return body + string(checkChar(body))
}

// FormatHubID shows a hub id as XXXX-XXXX-XXX.
func FormatHubID(id string) string { return id[:4] + "-" + id[4:8] + "-" + id[8:] }

var (
	hubIDSeparators = jsre.MustCompile(`[\s-]`, false)
	hubIDShape      = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{11}$`)
)

// NormalizeHubID accepts what a human types: lower case, dashes/spaces, O/o for 0, I/i/l/L for 1. ok is false when the
// input is malformed or the check character does not match.
func NormalizeHubID(input string) (string, bool) {
	s := strings.ToUpper(input)
	s = hubIDSeparators.ReplaceAllString(s, "")
	s = strings.NewReplacer("O", "0", "I", "1", "L", "1").Replace(s)
	if !hubIDShape.MatchString(s) {
		return "", false
	}
	if checkChar(s[:10]) != s[10] {
		return "", false
	}
	return s, true
}

// NewAgentKey is "ahk_" + 256 random bits, base64url.
func NewAgentKey() string { return "ahk_" + base64.RawURLEncoding.EncodeToString(randomBytes(32)) }

// NewDeviceCredential is "dvc_" + 256 random bits, base64url.
func NewDeviceCredential() string {
	return "dvc_" + base64.RawURLEncoding.EncodeToString(randomBytes(32))
}

// bindingAlphabet has no 0/1/I/O/L.
const bindingAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

func randomInt(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic("ids: no randomness available: " + err.Error())
	}
	return int(v.Int64())
}

// NewBindingCode is the short code shown on the phone AND on the agent side so concurrent asks cannot be mixed up.
// It starts at two characters and grows by one after 200 collisions with taken.
func NewBindingCode(taken map[string]bool) string {
	for length := 2; ; length++ {
		for i := 0; i < 200; i++ {
			var c strings.Builder
			for j := 0; j < length; j++ {
				c.WriteByte(bindingAlphabet[randomInt(len(bindingAlphabet))])
			}
			if !taken[c.String()] {
				return c.String()
			}
		}
	}
}

// ───────────────────────── risk ─────────────────────────

// Risks lists the risk levels from lowest to highest.
var Risks = []string{"low", "medium", "high"}

// RiskRank is the position of r in Risks, or -1 for an unknown value.
func RiskRank(r string) int {
	for i, x := range Risks {
		if x == r {
			return i
		}
	}
	return -1
}

// MaxRisk is the highest of its arguments, starting from "low".
func MaxRisk(rs ...string) string {
	best := "low"
	for _, r := range rs {
		if RiskRank(r) > RiskRank(best) {
			best = r
		}
	}
	return best
}

// ───────────────────────── hashing ─────────────────────────

// PayloadHash is the hash an approval is bound to, computed on the ORIGINAL action before any redaction.
// Empty strings count as absent, exactly like undefined in the Node hub.
func PayloadHash(a model.RawAction) string {
	m := map[string]any{}
	for k, v := range map[string]string{"kind": a.Kind, "tool": a.Tool, "command": a.Command, "cwd": a.Cwd, "detail": a.Detail} {
		if v != "" {
			m[k] = v
		}
	}
	return "sha256:" + SHA256Hex(Canonical(m))
}

// ───────────────────────── time ─────────────────────────

// ISO formats milliseconds since the epoch like JavaScript's Date.prototype.toISOString (UTC, millisecond precision).
// Years outside 0000..9999 are not supported.
func ISO(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

// ISOPtr is ISO for nullable columns: nil stays nil (JSON null).
func ISOPtr(ms *int64) *string {
	if ms == nil {
		return nil
	}
	s := ISO(*ms)
	return &s
}
