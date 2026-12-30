package main

// M3 打包：content.db（仅内容四表）+ manifest.json + pron.zip（uk/us，有音频时）。
// 设计见 docs/DESIGN_M3.md §4；例句音频不打包（转端侧 TTS，v0.3 决策）。

import (
	"archive/zip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BlackWacth/tilo-server/internal/content"
	"github.com/BlackWacth/tilo-server/internal/store"
)

// Package 生成 data/content/：content.db、manifest.json、audio-pron.zip。
// 幂等：version 由内容 sha256 推导，重跑稳定（generated_at 除外）。
func Package(dbPath, contentDir, audioDir string, withAudio bool) error {
	if err := os.MkdirAll(contentDir, 0o755); err != nil {
		return err
	}
	dbFile := filepath.Join(contentDir, "content.db")
	_ = os.Remove(dbFile) // VACUUM INTO 要求目标不存在

	// 1. 主库快照：VACUUM INTO 产出单文件（无 WAL），随后剥离用户表
	snap, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	if _, err := snap.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, strings.ReplaceAll(dbFile, "'", "''"))); err != nil {
		snap.Close()
		return fmt.Errorf("vacuum into content.db: %w", err)
	}
	snap.Close()

	// 2. 剥离用户表，只留内容四表——用户数据永不进内容包
	cdb, err := sql.Open("sqlite", dbFile)
	if err != nil {
		return err
	}
	for _, t := range []string{"refresh_tokens", "users"} {
		if _, err := cdb.Exec("DROP TABLE IF EXISTS " + t); err != nil {
			cdb.Close()
			return fmt.Errorf("drop %s: %w", t, err)
		}
	}
	if _, err := cdb.Exec(`VACUUM`); err != nil {
		cdb.Close()
		return fmt.Errorf("vacuum content.db: %w", err)
	}
	cdb.Close()

	// 3. 发音音频清单：仅 uk/us；无音频目录时只出数据包，不阻塞
	var files []content.AudioFile
	for _, kind := range []string{"uk", "us"} {
		entries, err := os.ReadDir(filepath.Join(audioDir, kind))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".mp3") {
				continue
			}
			p := filepath.Join(audioDir, kind, e.Name())
			sum, size, err := sha256File(p)
			if err != nil {
				return err
			}
			files = append(files, content.AudioFile{
				Path: "audio/" + kind + "/" + e.Name(), Kind: kind, Sha256: sum, Bytes: size,
			})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	// 4. pron.zip：设置页整包下载用（仅 -with-audio 且有音频时）
	var packs []content.PackFile
	if withAudio && len(files) > 0 {
		zipPath := filepath.Join(contentDir, "audio-pron.zip")
		if err := buildZip(zipPath, files, audioDir); err != nil {
			return fmt.Errorf("build audio-pron.zip: %w", err)
		}
		sum, size, err := sha256File(zipPath)
		if err != nil {
			return err
		}
		packs = append(packs, content.PackFile{Path: "audio-pron.zip", Sha256: sum, Bytes: size})
	}

	// 5. manifest：version = sha256(db.sha256 ‖ 按路径排序的音频 sha256) 前 12 位
	dbSum, dbSize, err := sha256File(dbFile)
	if err != nil {
		return err
	}
	h := sha256.New()
	h.Write([]byte(dbSum))
	var audioBytes int64
	for _, f := range files {
		h.Write([]byte(f.Sha256))
		audioBytes += f.Bytes
	}
	m := content.Manifest{
		Version:     hex.EncodeToString(h.Sum(nil))[:12],
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		DB:          content.DBInfo{Path: "content.db", Sha256: dbSum, Bytes: dbSize},
		Packs:       packs,
	}
	m.Audio.Files = files
	m.Audio.Bytes = audioBytes
	if err := m.Save(filepath.Join(contentDir, "manifest.json")); err != nil {
		return err
	}
	log.Printf("pack: content.db=%d bytes, audio files=%d (%d bytes), packs=%d, version=%s",
		dbSize, len(files), audioBytes, len(packs), m.Version)
	return nil
}

func sha256File(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// buildZip 音频整包。固定时间戳 + 按路径排序保证字节级确定（重跑 sha256 不变）；
// mp3 已压缩，用 Store 避免无谓的二次压缩。
func buildZip(zipPath string, files []content.AudioFile, audioDir string) error {
	_ = os.Remove(zipPath)
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for _, fi := range files {
		src, err := os.Open(filepath.Join(audioDir, strings.TrimPrefix(fi.Path, "audio/")))
		if err != nil {
			return err
		}
		hdr := &zip.FileHeader{
			Name:     fi.Path,
			Method:   zip.Store,
			Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC),
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			src.Close()
			return err
		}
		if _, err := io.Copy(w, src); err != nil {
			src.Close()
			return err
		}
		src.Close()
	}
	return zw.Close()
}
