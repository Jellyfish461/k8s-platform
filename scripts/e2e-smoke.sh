#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
. "$root/scripts/ops-env.sh"
export EXPECTED_COMMIT=${EXPECTED_COMMIT:-$(git -C "$root" rev-parse HEAD)}
export E2E_SCREENSHOT_DIR=${E2E_SCREENSHOT_DIR:-"$root/docs/img/e2e-smoke"}

cd "$root/web"
exec pnpm exec playwright test "$@"
