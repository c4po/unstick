package config

import (
	"strings"
	"testing"
	"time"
)

func load(t *testing.T, env map[string]string) (*Config, error) {
	t.Helper()
	return Load(func(k string) string { return env[k] })
}

func TestIdleTimeoutDefaultsAndBounds(t *testing.T) {
	c, err := load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Duration(c.IdleTimeoutSec) * time.Second; got != 65*time.Second {
		t.Fatalf("default idle timeout = %v, want 65s", got)
	}
	c, err = load(t, map[string]string{"HUB_IDLE_TIMEOUT_SEC": "620"})
	if err != nil || c.IdleTimeoutSec != 620 {
		t.Fatalf("620 should be accepted: %v %v", c, err)
	}
	for _, bad := range []string{"4", "3601", "-1", "soon"} {
		if _, err := load(t, map[string]string{"HUB_IDLE_TIMEOUT_SEC": bad}); err == nil {
			t.Errorf("HUB_IDLE_TIMEOUT_SEC=%q should be refused", bad)
		}
	}
}

func TestRequireRegisterToken(t *testing.T) {
	// off by default: localhost and the tests sign up without a code
	if _, err := load(t, nil); err != nil {
		t.Fatalf("open sign-up without a token must still start by default: %v", err)
	}
	cases := []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{"required, open, no token", map[string]string{"HUB_REQUIRE_REGISTER_TOKEN": "1"}, true},
		{"required, open, token set to empty", map[string]string{"HUB_REQUIRE_REGISTER_TOKEN": "1", "HUB_REGISTER_TOKEN": ""}, true},
		{"required, open, token present", map[string]string{"HUB_REQUIRE_REGISTER_TOKEN": "1", "HUB_REGISTER_TOKEN": "invite"}, false},
		{"required, closed, no token", map[string]string{"HUB_REQUIRE_REGISTER_TOKEN": "1", "HUB_REGISTRATION": "closed"}, false},
		{"not required, open, no token", map[string]string{"HUB_REQUIRE_REGISTER_TOKEN": "0"}, false},
	}
	for _, tc := range cases {
		_, err := load(t, tc.env)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", tc.name, err, tc.wantErr)
		}
		if err != nil && !strings.Contains(err.Error(), "HUB_REGISTER_TOKEN") {
			t.Errorf("%s: the error should name the variable: %v", tc.name, err)
		}
	}
}
