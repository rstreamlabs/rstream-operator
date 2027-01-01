#!/usr/bin/env bash
# See LICENSE file in the project root for license information.

set -euo pipefail

cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export PATH="$work:$PATH" INSTALL_LOG="$work/installs"
tools="$work/tools"

# Store the same path and module fields that go version -m reports.
cat >"$work/go" <<'GO'
#!/usr/bin/env bash
set -euo pipefail
case "$1" in
  install)
    pkg=${2%@*}
    name=${pkg##*/}
    case "$name" in
      v5) name=kustomize ;;
    esac
    echo "$2" >>"$INSTALL_LOG"
    printf 'path\t%s\nmod\t%s\t%s\n' "$pkg" "${pkg%/cmd/*}" "${2##*@}" >"$GOBIN/$name"
    chmod +x "$GOBIN/$name"
    ;;
  version) test "$2" = -m && cat "$3" ;;
  *) exit 1 ;;
esac
GO
chmod +x "$work/go"

unset MAKEFLAGS MAKEOVERRIDES CONTROLLER_GEN KUSTOMIZE ENVTEST
unset CONTROLLER_TOOLS_VERSION KUSTOMIZE_VERSION ENVTEST_VERSION
prepare() {
  make -s LOCALBIN="$tools" "$@" controller-gen kustomize envtest
}

prepare
test "$(wc -l <"$INSTALL_LOG")" -eq 3
: >"$INSTALL_LOG"
# Installing another tool changes the directory timestamp.
touch -t 200001010000 "$tools"/*
touch "$tools/other"
prepare
prepare LOCALBIN="$tools/."
test ! -s "$INSTALL_LOG"

prepare CONTROLLER_TOOLS_VERSION=v0.99.0
test "$(cat "$INSTALL_LOG")" = sigs.k8s.io/controller-tools/cmd/controller-gen@v0.99.0

: >"$INSTALL_LOG"
# Even matching versions cannot substitute for the requested package.
sed 's/^path.*/path wrong/' "$tools/setup-envtest" >"$work/wrong"
cat "$work/wrong" >"$tools/setup-envtest"
chmod -x "$tools/kustomize"
cp "$tools/controller-gen" "$work/custom"
prepare CONTROLLER_GEN="$work/custom"
test "$(wc -l <"$INSTALL_LOG")" -eq 2
cmp "$tools/controller-gen" "$work/custom"
if prepare CONTROLLER_GEN="$work/missing" 2>/dev/null; then
  echo "A missing override must fail." >&2
  exit 1
fi
test "$(wc -l <"$INSTALL_LOG")" -eq 2
