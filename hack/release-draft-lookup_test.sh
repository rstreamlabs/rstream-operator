#!/usr/bin/env bash
# See LICENSE file in the project root for license information.

set -euo pipefail

ROOT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
SELECTOR="${ROOT_DIR}/.github/scripts/select-release-by-tag.sh"
PAGES='[{"id":11,"tag_name":"v0.5.2","draft":false}]
[{"id":12,"tag_name":"v0.6.0","draft":true}]'
SELECTED=$(printf '%s\n' "$PAGES" | "$SELECTOR" v0.6.0)
jq --exit-status '.id == 12 and .draft == true' <<<"$SELECTED" >/dev/null

if printf '%s\n' "$PAGES" | "$SELECTOR" v9.9.9 >/dev/null 2>&1; then
  echo "A missing release tag must fail closed." >&2
  exit 1
fi
DUPLICATES='[{"id":12,"tag_name":"v0.6.0","draft":true}]
[{"id":13,"tag_name":"v0.6.0","draft":true}]'
if printf '%s\n' "$DUPLICATES" | "$SELECTOR" v0.6.0 >/dev/null 2>&1; then
  echo "Duplicate release tags must fail closed." >&2
  exit 1
fi
if printf '%s\n' 'not JSON' | "$SELECTOR" v0.6.0 >/dev/null 2>&1; then
  echo "Malformed release metadata must fail closed." >&2
  exit 1
fi

WORKFLOW="${ROOT_DIR}/.github/workflows/promote-release.yml"
LOOKUP=$(sed -n '/name: Find matching release candidate/,/name: Restore release candidate/p' "$WORKFLOW")
grep -F 'releases?per_page=100' <<<"$LOOKUP" >/dev/null
# These are literal workflow expressions, not shell expansions in this test.
# shellcheck disable=SC2016
grep -F 'ref: ${{ github.event.repository.default_branch }}' "$WORKFLOW" >/dev/null
# shellcheck disable=SC2016
grep -F './.promotion-policy/.github/scripts/select-release-by-tag.sh "$RELEASE_TAG"' <<<"$LOOKUP" >/dev/null
if grep -F 'releases/tags/' <<<"$LOOKUP" >/dev/null; then
  echo "Draft lookup must not use the published-only tag endpoint." >&2
  exit 1
fi

# Exercise the tag writer offline, including retries and similarly named tags.
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
export GITHUB_REPOSITORY=rstreamlabs/rstream-operator RELEASE_TAG=v1.29.3
export RELEASE_SHA=0123456789abcdef0123456789abcdef01234567
export TAG_STATE="$stage/ref.json"
cat >"$stage/gh" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  "api --paginate --slurp repos/$GITHUB_REPOSITORY/git/matching-refs/tags/$RELEASE_TAG")
    if [[ -f "$TAG_STATE" ]]; then
      jq -s '[.]' "$TAG_STATE"
    else
      printf '[[{"ref":"refs/tags/v1.29.30"}]]\n'
    fi
    ;;
  "api --method POST repos/$GITHUB_REPOSITORY/git/refs -f ref=refs/tags/$RELEASE_TAG -f sha=$RELEASE_SHA")
    [[ ! -e "$TAG_STATE" ]]
    jq -n --arg ref "refs/tags/$RELEASE_TAG" --arg sha "$RELEASE_SHA" \
      '{ref:$ref,object:{type:"commit",sha:$sha}}' >"$TAG_STATE"
    ;;
  "api repos/$GITHUB_REPOSITORY/git/ref/tags/$RELEASE_TAG")
    cat "$TAG_STATE"
    ;;
  *) exit 2 ;;
esac
STUB
chmod +x "$stage/gh"
export PATH="$stage:$PATH"
writer="$ROOT_DIR/.github/scripts/promote-module-tag.sh"
"$writer"
"$writer"
if RELEASE_SHA=ffffffffffffffffffffffffffffffffffffffff "$writer"; then
  echo "accepted a conflicting existing tag" >&2
  exit 1
fi
if RELEASE_TAG=main "$writer"; then
  echo "accepted a non-version ref" >&2
  exit 1
fi
