#!/usr/bin/env bash
# See LICENSE file in the project root for license information.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RENDERER="${ROOT_DIR}/hack/render-runtime-smoke-sample.sh"
OUTPUT="$("${RENDERER}" release-gate)"

if [[ "$(grep -cE '^  (name|namespace): release-gate$' <<<"${OUTPUT}")" -ne 3 ]]; then
  echo "custom namespace was not applied to every sample resource" >&2
  exit 1
fi
if grep -qE '^  (name|namespace): rstream-demo$' <<<"${OUTPUT}"; then
  echo "default namespace leaked into the rendered sample" >&2
  exit 1
fi
if ! grep -Eq '^          image: rstream/whoami:[0-9]+\.[0-9]+\.[0-9]+$' <<<"${OUTPUT}"; then
  echo "expected a versioned whoami image" >&2
  exit 1
fi
if ! diff -u "${ROOT_DIR}/config/samples/http_server.yaml" \
  <(sed -e 's/^  name: release-gate$/  name: rstream-demo/' \
        -e 's/^  namespace: release-gate$/  namespace: rstream-demo/' <<<"${OUTPUT}"); then
  echo "rendering changed fields outside namespace selection" >&2
  exit 1
fi
if "${RENDERER}" 'unsafe/value' >/dev/null 2>&1; then
  echo "unsafe namespace was accepted" >&2
  exit 1
fi
