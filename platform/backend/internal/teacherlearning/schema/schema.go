// Package schema owns teacher online learning, the Postgres schema
// teacher_learning: courses and intakes, teachers and where they teach, how
// far each is, and what it changed in their classroom
// (docs/migration/210-teacher-online-learning-manager.md).
//
// It lives beside the existing application's tables and changes none of them.
// Its migrations run only through `schemactl migrate --schema=teacher_learning`.
package schema

import (
	"embed"
	"io/fs"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ownedschema"
)

// Name is the schema teacher online learning owns. Nothing outside it is ever changed.
const Name = "teacher_learning"

// OwnerRole owns the schema; migrations run as it (SET ROLE). It holds no
// privilege on the existing application's tables (deploy/db/teacher_learning_roles.sql).
const OwnerRole = "edify_teacher_owner"

// WriterRole is the only role a migration may grant to.
const WriterRole = "edify_teacher_rw"

const lockKey = 7_425_051

//go:embed migrations/*.sql
var files embed.FS

// Spec is teacher_learning as internal/ownedschema describes a schema.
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
