// Package schema owns the regional organization, the Postgres schema
// org_structure: regions and their countries, who holds which position over
// what, lent authority, and what tasks, recommendations and online sessions
// hold beyond the existing tables (docs/migration/192-rvp-direct-reports.md).
//
// It lives beside the existing application's tables and changes none of them.
// Its migrations run only through `schemactl migrate --schema=org_structure`.
package schema

import (
	"embed"
	"io/fs"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ownedschema"
)

// Name is the schema the regional organization owns. Nothing outside it is ever changed.
const Name = "org_structure"

// OwnerRole owns the schema; migrations run as it (SET ROLE). It holds no
// privilege on the existing application's tables (deploy/db/org_roles.sql).
const OwnerRole = "edify_org_owner"

// WriterRole is the only role a migration may grant to.
const WriterRole = "edify_org_rw"

const lockKey = 7_425_041

//go:embed migrations/*.sql
var files embed.FS

// Spec is org_structure as internal/ownedschema describes a schema.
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
