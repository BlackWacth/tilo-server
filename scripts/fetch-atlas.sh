#!/bin/sh
# 下载 word-atlas 数据集（构建期一次性）。CC BY 4.0：https://github.com/designfuchen/word-atlas
set -e
URL="https://raw.githubusercontent.com/designfuchen/word-atlas/main/data/word-atlas.json"
OUT="${1:-data/word-atlas.json}"
mkdir -p "$(dirname "$OUT")"
curl -sL "$URL" -o "$OUT"
echo "downloaded -> $OUT ($(wc -c < "$OUT") bytes)"
