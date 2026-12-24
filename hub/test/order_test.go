package test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/c4po/unstick/hub/internal/ids"
	. "github.com/c4po/unstick/hub/internal/testhub"
)

// Keys and devices are listed in the order they were made, even when the clock cannot tell them apart. The test clock is frozen,
// so every row here has the same created_at: the old tie-break (a random id) put them in a random order.
func TestListsKeepCreationOrder(t *testing.T) {
	e := Start(t)
	tn := e.Signup()
	ctx := bgCtx()

	t.Run("keys", func(t *testing.T) {
		var want []string
		first, err := e.Hub.Accounts.ListKeys(ctx, tn.User)
		must(t, err == nil && len(first) == 1, "the signup key: %v", err)
		want = append(want, first[0].Name)
		for i := 0; i < 12; i++ {
			name := fmt.Sprintf("k%02d", i)
			_, err := e.Hub.Accounts.CreateKey(ctx, tn.User, M{"name": name})
			must(t, err == nil, "create %s: %v", name, err)
			want = append(want, name)
		}
		got, err := e.Hub.Accounts.ListKeys(ctx, tn.User)
		must(t, err == nil, "list: %v", err)
		var names []string
		for _, k := range got {
			names = append(names, k.Name)
		}
		eq(t, strings.Join(names, ","), strings.Join(want, ","), "key order")
		// ...and over HTTP
		var wire []string
		for _, k := range e.API("GET", "/v1/keys", Req{Device: tn.Device}).List("keys") {
			wire = append(wire, k.(map[string]any)["name"].(string))
		}
		eq(t, strings.Join(wire, ","), strings.Join(want, ","), "key order on the wire")
	})

	t.Run("devices", func(t *testing.T) {
		want := []string{"test phone"}
		for i := 0; i < 8; i++ {
			name := fmt.Sprintf("d%02d", i)
			_, err := e.Pool.Exec(ctx, `INSERT INTO devices(id, user_id, name, cred_hash, created_at, last_seen_at) VALUES($1,$2,$3,$4,$5,$5)`,
				ids.NewID("dev"), tn.User.ID, name, ids.SHA256Hex(ids.NewDeviceCredential()), int64(1_900_000_000_000))
			must(t, err == nil, "insert %s: %v", name, err)
			want = append(want, name)
		}
		got, err := e.Hub.Accounts.ListDevices(ctx, tn.User, tn.DeviceID)
		must(t, err == nil, "list: %v", err)
		var names []string
		for _, d := range got {
			names = append(names, *d.Name)
		}
		eq(t, strings.Join(names, ","), strings.Join(want, ","), "device order")
	})
}
