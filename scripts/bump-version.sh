#!/bin/sh
# 版本递增脚本：scripts/bump-version.sh [patch|minor|major]（默认 patch）
# 规则见 AGENT.md「版本管理」：每次 commit 必须递增版本并在 docs/CHANGELOG.md 追加一行。
set -e
cd "$(dirname "$0")/.."
KIND="${1:-patch}"
python3 - "$KIND" <<'PY'
import re, sys
kind = sys.argv[1]
p = 'internal/version/version.go'
s = open(p).read()
m = re.search(r'const Version = "(\d+)\.(\d+)\.(\d+)"', s)
if not m:
    sys.exit('version.go: Version const not found')
major, minor, patch = map(int, m.groups())
if kind == 'major':
    major += 1; minor = 0; patch = 0
elif kind == 'minor':
    minor += 1; patch = 0
elif kind == 'patch':
    patch += 1
else:
    sys.exit('usage: bump-version.sh [patch|minor|major]')
new = f'{major}.{minor}.{patch}'
open(p, 'w').write(s[:m.start()] + f'const Version = "{new}"' + s[m.end():])
print(new)
PY
