// Package content 内容包分发：manifest 加载（启动时）、version/manifest 端点、
// 音频与数据包静态路由。manifest 由 internal/etl 打包生成（docs/DESIGN_M3.md §4）。
package content

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"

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

// Handler 内容包分发。manifest 在启动时加载；缺失时端点返回 20004。
// 运行中内容更新（内置 updater 或手动替换 data/content）后可调用 Reload 刷新内存 manifest。
type Handler struct {
	dataDir  string
	mu       sync.RWMutex
	manifest *Manifest
}

// Load 加载 manifest；文件不存在不视为致命（20004 在端点内报）。
func Load(dataDir string) *Handler {
	h := &Handler{dataDir: dataDir}
	if err := h.Reload(); err != nil {
		log.Printf("content: load manifest.json: %v (端点将返回 20004)", err)
	}
	return h
}

// Reload 重新读取 manifest.json 到内存（内容包更新后调用，线程安全）。
func (h *Handler) Reload() error {
	raw, err := os.ReadFile(filepath.Join(h.dataDir, "content", "manifest.json"))
	if err != nil {
		h.mu.Lock()
		h.manifest = nil
		h.mu.Unlock()
		return err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	h.mu.Lock()
	h.manifest = &m
	h.mu.Unlock()
	return nil
}

func (h *Handler) current() *Manifest {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.manifest
}

// Version GET /api/v1/content/version — 客户端启动时比对本地版本，未变则零下载。
func (h *Handler) Version(w http.ResponseWriter, _ *http.Request) {
	m := h.current()
	if m == nil {
		api.WriteError(w, errs.ErrContentNotReady)
		return
	}
	api.WriteOK(w, http.StatusOK, map[string]any{
		"version":      m.Version,
		"generated_at": m.GeneratedAt,
		"audio":        map[string]any{"files": len(m.Audio.Files), "bytes": m.Audio.Bytes},
		"packs":        m.Packs,
	})
}

// Manifest GET /api/v1/content/manifest — 完整清单，客户端按 sha256 差量下载缺失文件。
func (h *Handler) Manifest(w http.ResponseWriter, _ *http.Request) {
	m := h.current()
	if m == nil {
		api.WriteError(w, errs.ErrContentNotReady)
		return
	}
	api.WriteOK(w, http.StatusOK, m)
}
