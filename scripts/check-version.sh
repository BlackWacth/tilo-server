#!/bin/sh
# 校验版本已相对 HEAD 递增（提交前跑；可装到 .git/hooks/pre-commit）
set -e
cd "$(dirname "$0")/.."
CUR=$(python3 -c "import re;print(re.search(r'const Version = \"([^\"]+)\"',open('internal/version/version.go').read()).group(1))")
OLD=$(git show HEAD:internal/version/version.go 2>/dev/null | python3 -c "import sys,re;m=re.search(r'const Version = \"([^\"]+)\"',sys.stdin.read());print(m.group(1) if m else '0.0.0')" || echo 0.0.0)
python3 - "$OLD" "$CUR" <<'PY'
import sys
def tup(v): return tuple(int(x) for x in v.split('.'))
old, cur = tup(sys.argv[1]), tup(sys.argv[2])
if cur <= old:
    sys.exit(f'版本未递增：HEAD={sys.argv[1]} 当前={sys.argv[2]}；先跑 scripts/bump-version.sh [patch|minor|major]')
print(f'版本 OK：{sys.argv[1]} -> {sys.argv[2]}')
PY
if ! grep -q "\[$CUR\]" docs/CHANGELOG.md 2>/dev/null; then
  echo "WARN: docs/CHANGELOG.md 里没有 [$CUR] 条目" >&2
fi
