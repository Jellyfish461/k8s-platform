package migrations

import "embed"

// FS contains the goose migrations used by both the platform and tests.
//
//go:embed *.sql
var FS embed.FS
