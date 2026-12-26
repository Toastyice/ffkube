#!/usr/bin/env bash
# Measures the quality of the ffkube code. Changes nothing in the
# project. Run it from the project root:
#
#   measure.sh            2 to 5 minutes
#   measure.sh --race     also the race detector, 2 to 10 minutes more
#
# Downloads golangci-lint and govulncheck on first use. Results go to a new
# folder below $TMPDIR, whose path is printed at the end.
set -uo pipefail

LINT_VERSION=2.16.0
LINT_SHA256=9bb2f6f4a1d527a30f4dbf185efcb6435e86578f3bef62eb0a476467ca15e758 # linux-amd64
VULN_VERSION=v1.11.0
TOOLS=${FFKUBE_TOOLS:-$HOME/.cache/ffkube-tools}

grep -q '^module github.com/Toastyice/ffkube$' go.mod 2>/dev/null || { echo "run this from the project root" >&2; exit 2; }
if ! command -v go >/dev/null; then
  for d in "$HOME"/sdk/go*/bin /usr/local/go/bin; do [ -x "$d/go" ] && PATH=$d:$PATH; done
fi
command -v go >/dev/null || { echo "go was not found" >&2; exit 2; }
export GOFLAGS="${GOFLAGS:--p=2}"
out=$(mktemp -d "${TMPDIR:-/tmp}/quality-XXXXXX")
title() { printf '\n== %s\n' "$*"; }

title "Version"
go version
git log -1 --format='commit %h, %cs' 2>/dev/null
[ -z "$(git status --porcelain 2>/dev/null)" ] || echo "with uncommitted changes"

title "Size"
count() { find api cmd internal -name '*.go' ! -name 'zz_generated*' "$@" -exec cat {} + | wc -l; }
echo "lines of code: $(count ! -name '*_test.go'), of tests: $(count -name '*_test.go')"

title "Formatting, go vet, go.mod (nothing below = good)"
gofmt -l api cmd internal
go vet ./...
go mod tidy -diff

title "Dependencies"
echo "direct: $(go list -m -f '{{if not (or .Indirect .Main)}}{{.Path}}{{end}}' all | wc -l)"
for b in ffkube-operator ffkube-converter; do
  echo "modules inside $b: $(go list -deps -f '{{with .Module}}{{.Path}}{{end}}' "./cmd/$b" | sort -u | grep -vc '^github.com/Toastyice/ffkube$')"
done

title "Known vulnerabilities in code that is really called"
go run "golang.org/x/vuln/cmd/govulncheck@$VULN_VERSION" ./... >"$out/vuln.txt" 2>&1
grep -E '^Vulnerability|Found in:|Fixed in:|No vulnerabilities|^Your code' "$out/vuln.txt" || tail -5 "$out/vuln.txt"

title "Linter"
lint=$TOOLS/golangci-lint-$LINT_VERSION
if [ ! -x "$lint" ]; then
  mkdir -p "$TOOLS"
  name=golangci-lint-$LINT_VERSION-linux-amd64
  curl -sfL -o "$out/lint.tar.gz" "https://github.com/golangci/golangci-lint/releases/download/v$LINT_VERSION/$name.tar.gz" &&
    echo "$LINT_SHA256  $out/lint.tar.gz" | sha256sum -c --quiet &&
    tar xzf "$out/lint.tar.gz" -C "$out" "$name/golangci-lint" && mv "$out/$name/golangci-lint" "$lint"
  rm -rf "$out/lint.tar.gz" "${out:?}/$name"
fi
export GOLANGCI_LINT_CACHE=$out/lintcache
"$lint" run --path-mode=abs --output.text.print-issued-lines=false

title "Hardest functions to follow (cognitive complexity over 20; look, do not count)"
cat >"$out/size.yml" <<'Y'
version: "2"
linters: { default: none, enable: [gocognit], settings: { gocognit: { min-complexity: 20 } } }
issues: { max-issues-per-linter: 0, max-same-issues: 0 }
Y
"$lint" run -c "$out/size.yml" --path-mode=abs --output.text.print-issued-lines=false |
  sed -nE "s|^$PWD/||; s/(.*:[0-9]+):[0-9]+: cognitive complexity ([0-9]+) of func (.*) is high.*/\2 \3 \1/p" | sort -rn
rm -rf "$out/lintcache"

title "Tests"
assets=$(make -s print-assets)
if [ -x "$assets/kube-scheduler" ]; then
  export KUBEBUILDER_ASSETS=$assets
else
  echo "WARNING: the cluster tests are skipped. Run 'make test-tools' first."
fi
go test -count=1 -parallel 4 -coverpkg=./cmd/...,./internal/... -coverprofile="$out/cover.out" ./... >"$out/test.txt" 2>&1
grep -E '^(ok|FAIL|---|panic)' "$out/test.txt" | sed 's/\tcoverage.*//'

title "Coverage: share of statements that ran in any test"
awk '/^mode/ {next} {k=$1" "$2; n[k]=$2; if ($3>0) hit[k]=1}
  END {for (k in n) {p=k; sub(/\/[^\/]*$/,"",p); t[p]+=n[k]; if (hit[k]) c[p]+=n[k]}
       for (p in t) printf "%5.1f%%  %4d statements  %s\n", 100*c[p]/t[p], t[p], p}' "$out/cover.out" | sort -k4
echo "cmd/ shows 0% although tests run both programs, because they run as separate programs."
echo
echo "Functions below 70%:"
go tool cover -func="$out/cover.out" | awk '{v=$NF; sub("%","",v)} v+0<70 && $1!="total:" {print "  "$NF, $2, $1}' | grep -v '/cmd/' | sort -n

if [ "${1:-}" = --race ]; then
  title "Race detector"
  go test -race -count=1 -parallel 2 -timeout 30m ./... >"$out/race.txt" 2>&1
  echo "exit code $?, data races: $(grep -c 'WARNING: DATA RACE' "$out/race.txt")"
  grep -E '^(ok|FAIL|---)' "$out/race.txt"
fi

title "Details"
echo "$out"
