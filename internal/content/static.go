package content

// 静态分发：/audio/ 单词发音、/content/db 数据包、/content/audio-pron.zip 发音整包。
// 公开无 JWT（immutable 缓存与鉴权头互斥，资产本身公开），路径白名单校验防穿越。

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/errs"
)

// 音频只采用单词发音 uk/us；例句朗读走端侧 TTS（M3 v0.3 定稿）。
var audioKinds = map[string]bool{"uk": true, "us": true}

// word_id 形如 library / o-clock / post-office，白名单字符防路径穿越。
var wordIDRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// Audio GET /audio/{kind}/{file} — 单词发音，immutable 强缓存（内容寻址，永不变更）。
func (h *Handler) Audio(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	file := r.PathValue("file")
	word := strings.TrimSuffix(file, ".mp3")
	if !audioKinds[kind] || word == file || !wordIDRe.MatchString(word) {
		api.WriteError(w, errs.ErrResNotFound)
		return
	}
	h.serveImmutable(w, r, filepath.Join(h.dataDir, "audio", kind, file), "audio/mpeg")
}

// DB GET /content/db — content.db 只读数据包（客户端全量替换本地库）。
func (h *Handler) DB(w http.ResponseWriter, r *http.Request) {
	h.serveImmutable(w, r, filepath.Join(h.dataDir, "content", "content.db"), "application/octet-stream")
}

// PronPack GET /content/audio-pron.zip — 发音整包 uk+us（设置页下载，可选）。
func (h *Handler) PronPack(w http.ResponseWriter, r *http.Request) {
	h.serveImmutable(w, r, filepath.Join(h.dataDir, "content", "audio-pron.zip"), "application/zip")
}

func (h *Handler) serveImmutable(w http.ResponseWriter, r *http.Request, path, contentType string) {
	f, err := os.Open(path)
	if err != nil {
		api.WriteError(w, errs.ErrResNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		api.WriteError(w, errs.ErrResNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, filepath.Base(path), st.ModTime(), f)
}
