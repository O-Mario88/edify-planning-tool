// Package schema owns the EdTech records, the Postgres schema edtech: the
// country EdTech plans and the regional strategy with their approvals, what
// is measured in schools, and who supplies and pays for it
// (docs/migration/193-regional-edtech-lead.md).
//
// It lives beside the existing application's tables and changes none of them.
// Its migrations run only through `schemactl migrate --schema=edtech`.
package schema

import (
	"embed"
	"io/fs"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ownedschema"
)

// Name is the schema the EdTech records own. Nothing outside it is ever changed.
const Name = "edtech"

// OwnerRole owns the schema; migrations run as it (SET ROLE). It holds no
// privilege on the existing application's tables (deploy/db/edtech_roles.sql).
const OwnerRole = "edify_edtech_owner"

// WriterRole is the only role a migration may grant to.
const WriterRole = "edify_edtech_rw"

const lockKey = 7_425_043

//go:embed migrations/*.sql
var files embed.FS

// Spec is edtech as internal/ownedschema describes a schema.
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
