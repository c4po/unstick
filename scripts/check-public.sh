#!/usr/bin/env bash
# This repository is PUBLIC. Fail when a tracked file looks like it leaks something that must stay private:
# signing keys and credentials, real-looking agent/device secrets, or a home directory path.
#
# Extra, project-private patterns (names, hosts, addresses) must NOT be written in this file, because this file is public too.
# Put them in the repository variable PUBLIC_CHECK_EXTRA (one extended regex, e.g. "alice|corp\.example"); CI passes it in
# the environment. Locally: PUBLIC_CHECK_EXTRA='...' scripts/check-public.sh
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

fail=0
report() { printf '::error::%s\n' "$1"; fail=1; }

# 1. files that must never be tracked at all
while IFS= read -r f; do
  case "$f" in
    *.p8|*.p12|*.pem|*.key|*.mobileprovision|*.cer|*.keychain*|*/AuthKey_*|AuthKey_*|*.env|*.db|*.sqlite|*.sqlite3)
      report "tracked file that must stay private: $f" ;;
  esac
done < <(git ls-files)

# 2. content patterns (text files only; this script and the CI config that names the patterns are excluded)
# Tests that deliberately contain fake secrets (they test the redaction code) are skipped for the secret patterns only.
FAKES=(':!server/test/sanitize.test.mjs' ':!server/test/asks.test.mjs' ':!server/test/identity.test.mjs' ':!server/test/chaos.test.mjs'
  ':!hub/internal/text/text_test.go' ':!hub/internal/text/parity_golden_test.go' ':!hub/internal/ids/ids_test.go'
  ':!hub/internal/validate/validate_test.go' ':!hub/internal/validate/testdata/gen_golden.mjs' ':!hub/internal/validate/testdata/validate_cases.json'
  ':!hub/test/asks_create_test.go' ':!hub/test/chaos_test.go' ':!hub/test/identity_test.go')
scan() { # scan <label> <regex> [grep -v filter] [skip fake-secret tests: 1]
  local label=$1 re=$2 filter=${3:-^$} skip=${4:-0} hits
  if [ "$skip" = 1 ]; then hits=$(git grep -nIE -e "$re" -- . ':!scripts/check-public.sh' "${FAKES[@]}"); else hits=$(git grep -nIE -e "$re" -- . ':!scripts/check-public.sh'); fi || true
  hits=$(printf '%s\n' "$hits" | grep -vE -e "$filter" | grep -v '^$' || true)
  if [ -n "$hits" ]; then report "$label"; printf '%s\n' "$hits" | cut -c1-200 | head -20; fi
}
scan "private key material"                       '-----BEGIN ([A-Z ]+ )?PRIVATE KEY-----' '^$' 1
scan "a real-looking agent key or device credential (fixtures say FIXTURE_ONLY)" '(ahk|dvc)_[A-Za-z0-9_-]{32,}' 'FIXTURE_ONLY' 1
scan "an APNs/App Store Connect key file name"    'AuthKey_[A-Z0-9]{10}\.p8' 'gitignore|\.md:|\.yml:|\.yaml:|\.sh:|check-public'
scan "a macOS home directory path"                '/Users/[A-Za-z0-9._-]+/' '/Users/(USER|someone|me|dev|you|name|user|runner)/|<'
scan "a GitHub token"                             'gh[pousr]_[A-Za-z0-9]{36,}' '^$' 1
scan "an AWS access key id"                       'AKIA[0-9A-Z]{16}' '^$' 1

if [ -n "${PUBLIC_CHECK_EXTRA:-}" ]; then
  scan "a project-private pattern (PUBLIC_CHECK_EXTRA)" "$PUBLIC_CHECK_EXTRA"
fi

if [ "$fail" -ne 0 ]; then
  echo "check-public: found things that should not be in a public repository" >&2
  exit 1
fi
echo "check-public: ok"
