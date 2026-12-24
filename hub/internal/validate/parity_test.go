package validate

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/model"
)

// The cases and the expected results in testdata/ were produced once by running the Node hub's validate.mjs (the generator is in
// commit 6996b0f, hub/internal/validate/testdata/gen_golden.mjs). This test checks that the Go port returns the same value, or the
// same error status, code and message, for every case.

type casesFile struct {
	Cfg struct {
		DefaultTTLSec int `json:"defaultTtlSec"`
		MaxTTLSec     int `json:"maxTtlSec"`
	} `json:"cfg"`
	Asks []struct {
		Name      string          `json:"name"`
		Body      json.RawMessage `json:"body"`
		ForceType *string         `json:"forceType"`
	} `json:"asks"`
	Answers []struct {
		Name string `json:"name"`
		Ask  struct {
			Type         string         `json:"type"`
			AllowComment bool           `json:"allow_comment"`
			Options      []model.Option `json:"options"`
			Spec         *model.Spec    `json:"spec"`
		} `json:"ask"`
		Body json.RawMessage `json:"body"`
	} `json:"answers"`
}

type goldenEntry struct {
	Name  string `json:"name"`
	OK    any    `json:"ok"`
	Error *struct {
		Status  int    `json:"status"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Crash string `json:"crash"`
}

type goldenFile struct {
	Asks    []goldenEntry `json:"asks"`
	Answers []goldenEntry `json:"answers"`
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

// body turns the case's wire body into what the HTTP layer would pass: a map, or nil for anything that is not an object.
func body(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	m, _ := v.(map[string]any)
	return m
}

func normalize(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// askShape renders an AskInput with the field names and presence rules of the Node object.
func askShape(in *model.AskInput) any {
	type shape struct {
		Type            string          `json:"type"`
		Source          string          `json:"source"`
		Title           string          `json:"title"`
		Body            string          `json:"body,omitempty"`
		Risk            string          `json:"risk"`
		Action          *model.Action   `json:"action,omitempty"`
		PayloadHash     string          `json:"payloadHash,omitempty"`
		Options         *[]model.Option `json:"options,omitempty"`
		Spec            *model.Spec     `json:"spec,omitempty"`
		AllowComment    bool            `json:"allowComment"`
		Thread          string          `json:"thread,omitempty"`
		Replaces        string          `json:"replaces,omitempty"`
		IdemKey         string          `json:"idemKey,omitempty"`
		Corr            string          `json:"corr,omitempty"`
		Challenge       string          `json:"challenge,omitempty"`
		Meta            *map[string]any `json:"meta,omitempty"`
		Flags           []string        `json:"flags"`
		Mode            string          `json:"mode"`
		RequireDelivery bool            `json:"requireDelivery"`
		TTLSec          int             `json:"ttlSec"`
		MaxTotalSec     int             `json:"maxTotalSec"`
		PushAfterSec    *int            `json:"pushAfterSec,omitempty"`
	}
	s := shape{
		Type: in.Type, Source: in.Source, Title: in.Title, Body: in.Body, Risk: in.Risk, Action: in.Action,
		PayloadHash: in.PayloadHash, Spec: in.Spec, AllowComment: in.AllowComment, Thread: in.Thread,
		Replaces: in.Replaces, IdemKey: in.IdemKey, Corr: in.Corr, Challenge: in.Challenge, Flags: in.Flags,
		Mode: in.Mode, RequireDelivery: in.RequireDelivery, TTLSec: in.TTLSec, MaxTotalSec: in.MaxTotalSec,
		PushAfterSec: in.PushAfterSec,
	}
	if in.Options != nil {
		s.Options = &in.Options
	}
	if in.Meta != nil {
		s.Meta = &in.Meta
	}
	return s
}

func answerShape(a *model.Answer) any {
	return struct {
		Action    string   `json:"action"`
		Comment   *string  `json:"comment"`
		OptionIDs []string `json:"option_ids"`
		Text      *string  `json:"text"`
		Reason    *string  `json:"reason"`
		Stop      bool     `json:"stop"`
	}{a.Action, a.Comment, a.OptionIDs, a.Text, a.Reason, a.Stop}
}

func compare(t *testing.T, g goldenEntry, got any, err error, normalizeOK func() any) {
	t.Helper()
	if g.Crash != "" {
		t.Skipf("the Node hub itself crashed on this input: %s", g.Crash)
	}
	if g.Error != nil {
		he, ok := err.(*herr.Error)
		if !ok {
			t.Fatalf("want error %d %s %q, got %v (%T)", g.Error.Status, g.Error.Code, g.Error.Message, got, err)
		}
		if he.Status != g.Error.Status || he.Code != g.Error.Code || he.Message != g.Error.Message {
			t.Fatalf("error mismatch\n got:  %d %s %q\n want: %d %s %q", he.Status, he.Code, he.Message, g.Error.Status, g.Error.Code, g.Error.Message)
		}
		return
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want, have := g.OK, normalizeOK(); !reflect.DeepEqual(want, have) {
		w, _ := json.MarshalIndent(want, "", " ")
		h, _ := json.MarshalIndent(have, "", " ")
		t.Fatalf("value mismatch\n got:\n%s\n want:\n%s", h, w)
	}
}

func TestAskParityWithNode(t *testing.T) {
	var cases casesFile
	var golden goldenFile
	readJSON(t, "testdata/validate_cases.json", &cases)
	readJSON(t, "testdata/validate_golden.json", &golden)
	if len(cases.Asks) != len(golden.Asks) || len(cases.Asks) < 100 {
		t.Fatalf("cases %d golden %d", len(cases.Asks), len(golden.Asks))
	}
	cfg := Config{DefaultTTLSec: cases.Cfg.DefaultTTLSec, MaxTTLSec: cases.Cfg.MaxTTLSec}
	for i, c := range cases.Asks {
		t.Run(c.Name, func(t *testing.T) {
			force := ""
			if c.ForceType != nil {
				force = *c.ForceType
			}
			in, err := Ask(body(t, c.Body), cfg, force)
			compare(t, golden.Asks[i], in, err, func() any { return normalize(t, askShape(in)) })
		})
	}
}

func TestAnswerParityWithNode(t *testing.T) {
	var cases casesFile
	var golden goldenFile
	readJSON(t, "testdata/validate_cases.json", &cases)
	readJSON(t, "testdata/validate_golden.json", &golden)
	if len(cases.Answers) != len(golden.Answers) || len(cases.Answers) < 50 {
		t.Fatalf("cases %d golden %d", len(cases.Answers), len(golden.Answers))
	}
	for i, c := range cases.Answers {
		t.Run(c.Name, func(t *testing.T) {
			ask := &model.Ask{Type: c.Ask.Type, AllowComment: c.Ask.AllowComment, Options: c.Ask.Options, Spec: c.Ask.Spec}
			a, err := Answer(ask, body(t, c.Body))
			if c.Name == "over the default max" {
				// Deliberate deviation: for an ask without a text spec the Node hub says "longer than undefined".
				if he, ok := err.(*herr.Error); !ok || he.Status != 400 || he.Message != "text is longer than 200" {
					t.Fatalf("got %v", err)
				}
				return
			}
			compare(t, golden.Answers[i], a, err, func() any { return normalize(t, answerShape(a)) })
		})
	}
}
