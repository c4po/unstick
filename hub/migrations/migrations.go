// Package migrations embeds the SQL migrations so the hub binary carries its own schema.
//
// Rules (docs/ARCHITECTURE once written): forward only; every migration must keep working for the PREVIOUS release of the
// hub, because during a rolling update old and new pods run side by side. Add first, remove a release later.
package migrations

import "embed"

// FS holds the goose migration files.
//
//go:embed *.sql
var FS embed.FS
