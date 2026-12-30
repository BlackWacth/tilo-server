// Package content 内容包分发：manifest 加载（启动时）、version/manifest 端点、
// 音频与数据包静态路由。manifest 由 internal/etl 打包生成（docs/DESIGN_M3.md §4）。
package content

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/errs"
)

type AudioFile struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Sha256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type PackFile struct {
	Path   string `json:"path"`
	Sha256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type DBInfo struct {
	Path   string `json:"path"`
	Sha256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type AudioSummary struct {
	Files []AudioFile `json:"files"`
	Bytes int64       `json:"bytes"`
}

// Manifest 内容包清单：version 由内容 sha256 推导，客户端只靠它判断是否更新。
type Manifest struct {
	Version     string       `json:"version"`
	GeneratedAt string       `json:"generated_at"`
	DB          DBInfo       `json:"db"`
	Audio       AudioSummary `json:"audio"`
	Packs       []PackFile   `json:"packs"`
}

// Save 写 manifest.json（缩进格式，便于人读与 diff）。
func (m *Manifest) Save(path string) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// Handler 内容包分发。manifest 在启动时加载；缺失时端点返回 20004
// （服务端未跑 ETL -with-audio）；运行中重跑 ETL 需重启进程以刷新。
type Handler struct {
	dataDir  string
	manifest *Manifest
}

// Load 加载 manifest；文件不存在不视为致命（20004 在端点内报）。
func Load(dataDir string) *Handler {
	h := &Handler{dataDir: dataDir}
	raw, err := os.ReadFile(filepath.Join(dataDir, "content", "manifest.json"))
	if err != nil {
		return h
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		log.Printf("content: parse manifest.json: %v", err)
		return h
	}
	h.manifest = &m
	return h
}

// Version GET /api/v1/content/version — 客户端启动时比对本地版本，未变则零下载。
func (h *Handler) Version(w http.ResponseWriter, _ *http.Request) {
	if h.manifest == nil {
		api.WriteError(w, errs.ErrContentNotReady)
		return
	}
	m := h.manifest
	api.WriteOK(w, http.StatusOK, map[string]any{
		"version":      m.Version,
		"generated_at": m.GeneratedAt,
		"audio":        map[string]any{"files": len(m.Audio.Files), "bytes": m.Audio.Bytes},
		"packs":        m.Packs,
	})
}

// Manifest GET /api/v1/content/manifest — 完整清单，客户端按 sha256 差量下载缺失文件。
func (h *Handler) Manifest(w http.ResponseWriter, _ *http.Request) {
	if h.manifest == nil {
		api.WriteError(w, errs.ErrContentNotReady)
		return
	}
	api.WriteOK(w, http.StatusOK, h.manifest)
}
