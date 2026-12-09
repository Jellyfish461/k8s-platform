package rules

import (
	"embed"
	"io/fs"
)

//go:embed builtin/diagnosis/*.yaml
var builtinDiagnosis embed.FS

// BuiltinDiagnosisFS returns the embedded diagnosis rule files.
func BuiltinDiagnosisFS() fs.FS {
	definitions, err := fs.Sub(builtinDiagnosis, "builtin/diagnosis")
	if err != nil {
		panic(err)
	}
	return definitions
}
