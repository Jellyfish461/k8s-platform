#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
go test ./internal/knowledge -run '^TestKnowledgeGoldenBaseline$' -count=1 -v
