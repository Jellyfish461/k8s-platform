package suppression

import (
	"embed"
	"io/fs"
)

//go:embed builtin/*.yaml
var builtinRules embed.FS

func BuiltinRulesFS() fs.FS {
	definitions, err := fs.Sub(builtinRules, "builtin")
	if err != nil {
		panic(err)
	}
	return definitions
}
