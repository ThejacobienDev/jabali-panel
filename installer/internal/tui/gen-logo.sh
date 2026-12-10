#!/usr/bin/env bash
# Regenerate logo.ansi — the brand art on the installer's welcome screen.
#
# Run from the repo root:  bash installer/internal/tui/gen-logo.sh
#
# Flatten the transparent Yaseir cloud onto black before running chafa.
# This keeps transparent cells from resetting the installer's background.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../../.."

src="panel-ui/public/images/jabali_logo_dark.png"
out="installer/internal/tui/logo.ansi"
tmp="$(mktemp -t jabali-logo-XXXXXX.png)"
trap 'rm -f "$tmp"' EXIT

for bin in magick chafa; do
  command -v "$bin" >/dev/null 2>&1 || { echo "need $bin on PATH" >&2; exit 1; }
done

magick "$src" -background black -alpha remove -alpha off "$tmp"
chafa --bg black --size 56x17 --symbols vhalf --colors full "$tmp" > "$out"

echo "wrote $out ($(wc -l < "$out") rows)"
echo "verify with: go test ./installer/internal/tui/ -run TestLogo"
