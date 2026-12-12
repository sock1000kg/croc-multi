#!/bin/sh
# Opens multi-ui: builds croc from this checkout, then opens the browser.
set -e
cd "$(dirname "$0")/../.."
if command -v go >/dev/null 2>&1; then
  go build -o bin/multi-ui/multi-ui ./tools/multi-ui
fi
if [ ! -x bin/multi-ui/multi-ui ]; then
  echo "Cần cài Go trước: https://go.dev/dl/ rồi chạy lại." >&2
  exit 1
fi
exec bin/multi-ui/multi-ui "$@"
