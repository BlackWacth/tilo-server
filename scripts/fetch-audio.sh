#!/bin/sh
# 下载 word-atlas 单词发音音频（仅 uk/us，共 ~14,596 个 mp3，120MB，CC BY 4.0）。
# 例句音频不下载：句子朗读走端侧 TTS（docs/DESIGN_M3.md §0.1 决策）。
# 用法：scripts/fetch-audio.sh [输出目录]（默认 data）
set -e
REPO="designfuchen/word-atlas"
OUT="${1:-data}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

mkdir -p "$OUT/audio"

# 1) 优先 GitHub Releases 打包资产（远小于整仓 tarball）
ASSET_URL=$(curl -s "https://api.github.com/repos/$REPO/releases/latest" | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
    for a in d.get("assets", []):
        n = a["name"].lower()
        if "audio" in n or "pron" in n:
            print(a["browser_download_url"])
            break
except Exception:
    pass' || true)

ARCHIVE="$TMP/repo.tgz"
if [ -n "$ASSET_URL" ]; then
  echo "release asset: $ASSET_URL"
  curl -sL "$ASSET_URL" -o "$ARCHIVE"
else
  echo "no audio release asset; downloading repo tarball (~700MB, 一次性)"
  curl -sL "https://codeload.github.com/$REPO/tar.gz/refs/heads/main" -o "$ARCHIVE"
fi

mkdir -p "$TMP/x"
tar -xzf "$ARCHIVE" -C "$TMP/x"
SRC=$(find "$TMP/x" -type d -path "*public/atlas/audio" | head -1)
[ -n "$SRC" ] || { echo "audio dir not found in archive"; exit 1; }

for kind in uk us; do
  mkdir -p "$OUT/audio/$kind"
  cp "$SRC/$kind/"*.mp3 "$OUT/audio/$kind/"
done

# 2) 抽验 sha256（≤100 个文件，对照上游 PUBLIC_MANIFEST.json）
curl -s "https://raw.githubusercontent.com/$REPO/main/PUBLIC_MANIFEST.json" -o "$TMP/manifest.json"
python3 - "$OUT" "$TMP/manifest.json" <<'EOF'
import hashlib, json, os, random, sys
out, mf = sys.argv[1], sys.argv[2]
m = json.load(open(mf))
up = {i["path"]: i for i in m["items"] if i["path"].startswith("public/atlas/audio/")}
local = []
for kind in ("uk", "us"):
    d = os.path.join(out, "audio", kind)
    for n in os.listdir(d):
        if n.endswith(".mp3"):
            local.append(f"public/atlas/audio/{kind}/{n}")
random.seed(42)
sample = random.sample(local, min(100, len(local)))
bad = 0
for p in sample:
    fp = os.path.join(out, p.removeprefix("public/atlas/"))
    h = hashlib.sha256(open(fp, "rb").read()).hexdigest()
    if p not in up or h != up[p]["sha256"]:
        bad += 1
        print("MISMATCH", p)
print(f"spot check: {len(sample)-bad}/{len(sample)} ok, local files={len(local)}")
sys.exit(1 if bad else 0)
EOF

echo "audio ready: $(find "$OUT/audio" -name '*.mp3' | wc -l) files"
