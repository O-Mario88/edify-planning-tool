// Package schema owns what each person chose about their notifications, the
// Postgres schema notice_settings (docs/migration/202-phone-notifications.md):
// which kinds reach their phone, computer and email, quiet hours, sound and
// previews. The devices themselves, and the notices, stay the existing
// application's tables.
//
// Its migrations run only through `schemactl migrate --schema=notice_settings`.
package schema

import (
	"embed"
	"io/fs"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ownedschema"
)

// Name is the schema the settings own. Nothing outside it is ever changed.
const Name = "notice_settings"

// OwnerRole owns the schema; migrations run as it (SET ROLE). It holds no
// privilege on the existing application's tables
// (deploy/db/notice_settings_roles.sql).
const OwnerRole = "edify_notice_settings_owner"

// WriterRole is the only role a migration may grant to.
const WriterRole = "edify_notice_settings_rw"

const lockKey = 7_425_044

//go:embed migrations/*.sql
var files embed.FS

// Spec is notice_settings as internal/ownedschema describes a schema.
var Spec = ownedschema.Spec{
	Name:       Name,
	OwnerRole:  OwnerRole,
	WriterRole: WriterRole,
	Files:      mustSub(files, "migrations"),
	LockKey:    lockKey,
}

func mustSub(root fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(root, dir)
	if err != nil {
		panic(err) // embedded at build time
	}
	return sub
}
