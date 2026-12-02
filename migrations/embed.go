package migrations

import "embed"

// FS embeds SQL migration files so migrations can run identically from binaries and tests.
//
//go:embed *.sql
var FS embed.FS
