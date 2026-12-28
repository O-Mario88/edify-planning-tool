// Package schema owns the Regional Program Lead's records, the Postgres
// schema program_lead: follow-ups and where each came from, quality
// observations, country reviews, coaching and staff development, good
// practices, reports and recommendations
// (docs/migration/220-regional-program-lead.md).
//
// It lives beside the existing application's tables and changes none of them.
// Its migrations run only through `schemactl migrate --schema=program_lead`.
package schema

import (
	"embed"
	"io/fs"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ownedschema"
)

// Name is the schema these records own. Nothing outside it is ever changed.
const Name = "program_lead"

// OwnerRole owns the schema; migrations run as it (SET ROLE). It holds no
// privilege on the existing application's tables
// (deploy/db/program_lead_roles.sql).
const OwnerRole = "edify_program_lead_owner"

// WriterRole is the only role a migration may grant to.
const WriterRole = "edify_program_lead_rw"

const lockKey = 7_425_052

//go:embed migrations/*.sql
var files embed.FS

// Spec is program_lead as internal/ownedschema describes a schema.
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
