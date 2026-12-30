// Package updater 内容自动更新：定时检查上游 word-atlas main，拉取新数据、
// 校验、用内置 ETL 在暂存区构建新版内容包、生成差异报告、备份旧 content.db、
// 原子替换到运行库与 data/{content,audio}，并刷新服务端内存 manifest。
//
// 设计见 docs/CONTENT_UPDATE.md。全部能力属于服务端项目本身：
// 部署 tilo-server 后只要配置 TILO_CONTENT_AUTO_UPDATE=1（及可选时间），定时器即生效；
// 也可用 `tilo-server update-content [--check|--force]` 手动执行一次。
package updater

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BlackWacth/tilo-server/internal/etl"
)

// Config 更新器配置。默认从数据库路径推导各目录（data/ 下 content、audio、updates、backups、staging）。
type Config struct {
	DBPath       string
	Repo         string // 上游仓库 owner/repo
	APIBase      string // GitHub API（检测 main commit）
	RawBase      string // raw.githubusercontent.com（word-atlas.json / PUBLIC_MANIFEST.json）
	CodeloadBase string // codeload.github.com（tarball 取音频）
	LessonSize   int

	ContentDir  string // data/content
	AudioDir    string // data/audio
	StatePath   string // data/content_state.json
	UpdatesDir  string // data/updates（更新记录 + 差异报告）
	BackupsDir  string // data/backups/<旧 version>/{content.db,manifest.json,tilo.db}
	StagingRoot string // data/staging/<commit>

	Client *http.Client
	Now    func() time.Time
	Logf   func(format string, args ...any)
	Reload func() error // 内容目录替换后刷新服务端内存 manifest（服务内运行时使用）
}

// DefaultConfig 依据 db 路径推导默认配置（目录都在 db 所在 data 目录下）。
func DefaultConfig(dbPath string) *Config {
	dataDir := filepath.Dir(dbPath)
	return &Config{
		DBPath:       dbPath,
		Repo:         "designfuchen/word-atlas",
		APIBase:      "https://api.github.com",
		RawBase:      "https://raw.githubusercontent.com",
		CodeloadBase: "https://codeload.github.com",
		LessonSize:   10,
		ContentDir:   filepath.Join(dataDir, "content"),
		AudioDir:     filepath.Join(dataDir, "audio"),
		StatePath:    filepath.Join(dataDir, "content_state.json"),
		UpdatesDir:   filepath.Join(dataDir, "updates"),
		BackupsDir:   filepath.Join(dataDir, "backups"),
		StagingRoot:  filepath.Join(dataDir, "staging"),
		Client:       &http.Client{Timeout: 0},
		Now:          func() time.Time { return time.Now() },
		Logf:         log.Printf,
	}
}

// State 持久化的更新状态（data/content_state.json）。
type State struct {
	UpstreamCommit string `json:"upstream_commit"`           // 当前内容构建所基于的上游 main commit
	ContentVersion string `json:"content_version"`           // 当前内容包 manifest version
	LastCheckAt    string `json:"last_check_at,omitempty"`   // 最近一次检查时间（UTC RFC3339）
	LastCheckDate  string `json:"last_check_date,omitempty"` // 最近一次检查日期（服务器本地时区 YYYY-MM-DD，用于 everyDays 判定）
	LastUpdateAt   string `json:"last_update_at,omitempty"`  // 最近一次成功更新时间（UTC）
	LastResult     string `json:"last_result,omitempty"`     // up-to-date | updated | error
	LastError      string `json:"last_error,omitempty"`
}

// Result 一次检查/更新的结果。
type Result struct {
	Changed        bool
	Updated        bool
	UpstreamCommit string
	OldVersion     string
	NewVersion     string
	WordsOld       int
	WordsNew       int
	SentencesOld   int
	SentencesNew   int
	LessonsOld     int
	LessonsNew     int
	AudioAdded     int
	AudioRemoved   int
	AudioChanged   int
	ReportPath     string
	BackupDir      string
}

func (c *Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Config) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// LoadState 读取状态文件；不存在返回零值。
func (c *Config) LoadState() State {
	var st State
	raw, err := os.ReadFile(c.StatePath)
	if err != nil {
		return st
	}
	_ = json.Unmarshal(raw, &st)
	return st
}

func (c *Config) saveState(st State) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.StatePath), 0o755); err != nil {
		return err
	}
	tmp := c.StatePath + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, c.StatePath)
}

// RemoteCommit 查询上游 main 的 commit sha（GitHub API）。
func (c *Config) RemoteCommit(ctx context.Context) (string, error) {
	u := fmt.Sprintf("%s/repos/%s/commits/main",
		strings.TrimRight(c.APIBase, "/"), c.Repo)
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "tilo-server-content-updater")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("github api: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github api: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Sha string `json:"sha"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.Sha) < 7 {
		return "", fmt.Errorf("github api: bad response")
	}
	return out.Sha, nil
}

// Check 只检测是否有更新（不下载、不写状态文件）。
func (c *Config) Check(ctx context.Context) (commit string, changed bool, err error) {
	commit, err = c.RemoteCommit(ctx)
	if err != nil {
		return "", false, err
	}
	st := c.LoadState()
	curVer := c.currentVersion()
	return commit, commit != st.UpstreamCommit || (st.ContentVersion != "" && st.ContentVersion != curVer), nil
}

// CurrentVersion 当前磁盘上 content/manifest.json 的 version（缺失返回空串）。
func (c *Config) CurrentVersion() string { return c.currentVersion() }

func (c *Config) currentVersion() string {
	raw, err := os.ReadFile(filepath.Join(c.ContentDir, "manifest.json"))
	if err != nil {
		return ""
	}
	var m struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	return m.Version
}

func (c *Config) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return http.DefaultClient
}

// Update 检查并执行一次更新。force=true 时即使上游 commit 未变也重建。
// db 是服务端当前运行的数据库连接（用于快照、对比与内容表替换）。
func (c *Config) Update(ctx context.Context, db *sql.DB, force bool) (Result, error) {
	res := Result{OldVersion: c.currentVersion()}
	now := c.now()
	st := c.LoadState()

	commit, err := c.RemoteCommit(ctx)
	if err != nil {
		st.LastCheckAt = now.UTC().Format(time.RFC3339)
		st.LastCheckDate = now.Format("2006-01-02")
		st.LastResult = "error"
		st.LastError = err.Error()
		_ = c.saveState(st)
		return res, err
	}
	res.UpstreamCommit = commit
	st.LastCheckAt = now.UTC().Format(time.RFC3339)
	st.LastCheckDate = now.Format("2006-01-02")

	if !force && commit == st.UpstreamCommit && (st.ContentVersion == "" || st.ContentVersion == res.OldVersion) {
		st.LastResult = "up-to-date"
		st.LastError = ""
		_ = c.saveState(st)
		c.logf("content update: up-to-date (upstream %s, content %s)", short(commit), res.OldVersion)
		return res, nil
	}

	res, err = c.runUpdate(ctx, db, commit, now, res)
	if err != nil {
		st.LastResult = "error"
		st.LastError = err.Error()
		_ = c.saveState(st)
		_ = c.appendLogLine(now, commit, res, "error: "+err.Error(), "")
		c.logf("content update: FAILED: %v", err)
		return res, err
	}
	if res.Updated {
		st.UpstreamCommit = commit
		st.ContentVersion = res.NewVersion
		st.LastUpdateAt = now.UTC().Format(time.RFC3339)
		st.LastResult = "updated"
	} else {
		// 上游 commit 有变化但内容未变：仅更新 upstream commit 记录
		st.UpstreamCommit = commit
		if res.NewVersion != "" {
			st.ContentVersion = res.NewVersion
		}
		st.LastResult = "up-to-date"
	}
	st.LastError = ""
	_ = c.saveState(st)
	_ = c.appendLogLine(now, commit, res, st.LastResult, res.ReportPath)
	return res, nil
}

// runUpdate 完整更新流水线（staging 下载 → 全量校验 → ETL 构建 → 对比 → 备份 → 应用）。
func (c *Config) runUpdate(ctx context.Context, db *sql.DB, commit string, now time.Time, res Result) (Result, error) {
	staging := filepath.Join(c.StagingRoot, commit)
	if err := os.RemoveAll(staging); err != nil {
		return res, err
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return res, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()

	c.logf("content update: upstream %s -> fetching (repo %s)", short(commit), c.Repo)

	// 1) 拉 word-atlas.json 与上游 PUBLIC_MANIFEST.json
	atlasPath := filepath.Join(staging, "word-atlas.json")
	if err := c.download(ctx, fmt.Sprintf("%s/%s/%s/data/word-atlas.json", strings.TrimRight(c.RawBase, "/"), c.Repo, commit), atlasPath); err != nil {
		return res, fmt.Errorf("fetch word-atlas.json: %w", err)
	}
	if _, err := etl.LoadAtlas(atlasPath); err != nil {
		return res, fmt.Errorf("validate word-atlas.json: %w", err)
	}
	upManifestPath := filepath.Join(staging, "PUBLIC_MANIFEST.json")
	if err := c.download(ctx, fmt.Sprintf("%s/%s/%s/PUBLIC_MANIFEST.json", strings.TrimRight(c.RawBase, "/"), c.Repo, commit), upManifestPath); err != nil {
		return res, fmt.Errorf("fetch PUBLIC_MANIFEST.json: %w", err)
	}
	expected, err := readUpstreamAudioManifest(upManifestPath)
	if err != nil {
		return res, fmt.Errorf("parse PUBLIC_MANIFEST.json: %w", err)
	}

	// 2) 拉 tarball 流式解出 audio/{uk,us}/*.mp3，并逐文件校验 sha256
	archiveURL := fmt.Sprintf("%s/%s/tar.gz/%s", strings.TrimRight(c.CodeloadBase, "/"), c.Repo, commit)
	got, err := c.fetchAudioFromArchive(ctx, archiveURL, filepath.Join(staging, "audio"))
	if err != nil {
		return res, fmt.Errorf("fetch audio archive: %w", err)
	}
	if err := verifyAudio(expected, got); err != nil {
		return res, err
	}
	c.logf("content update: audio verified %d files", len(got))

	// 3) 快照当前主库到 staging（保留 users/progress，ETL 只重建内容表）
	stagingDB := filepath.Join(staging, "tilo.db")
	if err := vacuumInto(db, stagingDB); err != nil {
		return res, fmt.Errorf("snapshot db: %w", err)
	}
	// 4) 内置 ETL 在 staging 构建新版内容包（content.db + manifest + pron.zip）
	stagingContent := filepath.Join(staging, "content")
	er, err := etl.Run(stagingDB, atlasPath, stagingContent, etl.Options{LessonSize: c.LessonSize, WithAudio: true})
	if err != nil {
		return res, fmt.Errorf("etl staging: %w", err)
	}
	newVer := er.Pack.Version
	res.NewVersion = newVer
	res.WordsNew, res.SentencesNew, res.LessonsNew = er.Words, er.Sentences, er.Lessons

	// 5) 新旧对比（old 从运行库/旧 manifest 读取）
	res.WordsOld, res.SentencesOld, res.LessonsOld = tableCounts(db)
	oldAudio := audioHashMapFromManifest(filepath.Join(c.ContentDir, "manifest.json"))
	newAudio := audioHashMapFromManifest(filepath.Join(stagingContent, "manifest.json"))
	for p, nh := range newAudio {
		oh, ok := oldAudio[p]
		switch {
		case !ok:
			res.AudioAdded++
		case oh != nh:
			res.AudioChanged++
		}
	}
	for p := range oldAudio {
		if _, ok := newAudio[p]; !ok {
			res.AudioRemoved++
		}
	}
	sdb, err := sql.Open("sqlite", stagingDB)
	if err != nil {
		return res, fmt.Errorf("open staging db: %w", err)
	}
	wordsAdded, wordsRemoved := diffWordSets(db, sdb)
	sentAdded, sentRemoved := diffSentenceSets(db, sdb)
	_ = sdb.Close()

	// 内容完全一致（版本没变）→ 无需切换
	if newVer == res.OldVersion {
		res.Changed = false
		c.logf("content update: upstream %s rebuilt but content unchanged (version %s)", short(commit), newVer)
		return res, nil
	}
	res.Changed = true

	// 6) 备份上一次 content.db（+ manifest + 应用前主库快照）
	backupDir := ""
	if res.OldVersion != "" {
		backupDir = filepath.Join(c.BackupsDir, res.OldVersion)
		if err := os.MkdirAll(backupDir, 0o755); err != nil {
			return res, err
		}
		for _, f := range []string{"content.db", "manifest.json", "audio-pron.zip"} {
			src := filepath.Join(c.ContentDir, f)
			if _, err := os.Stat(src); err == nil {
				if err := copyFile(src, filepath.Join(backupDir, f)); err != nil {
					return res, fmt.Errorf("backup %s: %w", f, err)
				}
			}
		}
		if err := copyFile(stagingDB, filepath.Join(backupDir, "tilo.db")); err != nil {
			return res, fmt.Errorf("backup db snapshot: %w", err)
		}
		res.BackupDir = backupDir
		c.logf("content update: backup previous content %s -> %s", res.OldVersion, backupDir)
	}

	// 7) 差异报告（先写好，切换后落 updates 目录）
	report := renderReport(now, commit, res, wordsAdded, wordsRemoved, sentAdded, sentRemoved, oldAudio, newAudio)

	// 8) 应用：内容表替换到运行库（ATTACH staging db + 单事务）→ 切换 content/audio 目录 → Reload
	if err := applyContentTables(db, stagingDB); err != nil {
		return res, fmt.Errorf("apply content tables: %w", err)
	}
	if err := c.swapDirs(stagingContent, staging, stagingDB); err != nil {
		// 尽量回滚
		if backupDir != "" {
			_ = applyContentTables(db, filepath.Join(backupDir, "tilo.db"))
		}
		return res, fmt.Errorf("swap dirs: %w", err)
	}
	cleanup = false
	_ = os.RemoveAll(staging)

	if c.Reload != nil {
		if err := c.Reload(); err != nil {
			c.logf("content update: reload manifest failed: %v", err)
		}
	}

	// 9) 落差异报告 + 清理旧备份（保留最近 3 份）
	if err := os.MkdirAll(c.UpdatesDir, 0o755); err != nil {
		return res, err
	}
	reportName := fmt.Sprintf("%s-%s-%s.md", now.UTC().Format("20060102-150405"), res.OldVersion, newVer)
	reportPath := filepath.Join(c.UpdatesDir, reportName)
	if err := os.WriteFile(reportPath, []byte(report), 0o644); err != nil {
		c.logf("content update: write report failed: %v", err)
	}
	res.ReportPath = reportPath
	pruneBackups(c.BackupsDir, 3)

	res.Updated = true
	c.logf("content update: updated %s -> %s (words %d->%d, sentences %d->%d, lessons %d->%d, audio +%d -%d ~%d)",
		res.OldVersion, newVer, res.WordsOld, res.WordsNew, res.SentencesOld, res.SentencesNew,
		res.LessonsOld, res.LessonsNew, res.AudioAdded, res.AudioRemoved, res.AudioChanged)
	return res, nil
}

// swapDirs 把 staging 的 content/ 与 audio/ 替换到运行目录（旧目录先改成 .prev，成功后再删）。
func (c *Config) swapDirs(stagingContent, staging, stagingDB string) error {
	stagingAudio := filepath.Join(staging, "audio")
	// 先移走旧的 content 与 audio
	prevContent := c.ContentDir + ".prev"
	prevAudio := c.AudioDir + ".prev"
	_ = os.RemoveAll(prevContent)
	_ = os.RemoveAll(prevAudio)
	hadContent := true
	if err := os.Rename(c.ContentDir, prevContent); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		hadContent = false
	}
	hadAudio := true
	if err := os.Rename(c.AudioDir, prevAudio); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			if hadContent {
				_ = os.Rename(prevContent, c.ContentDir)
			}
			return err
		}
		hadAudio = false
	}
	// 再放新的
	if err := os.Rename(stagingContent, c.ContentDir); err != nil {
		if hadContent {
			_ = os.Rename(prevContent, c.ContentDir)
		}
		if hadAudio {
			_ = os.Rename(prevAudio, c.AudioDir)
		}
		return err
	}
	if err := os.Rename(stagingAudio, c.AudioDir); err != nil {
		_ = os.Rename(c.ContentDir, stagingContent)
		if hadContent {
			_ = os.Rename(prevContent, c.ContentDir)
		}
		if hadAudio {
			_ = os.Rename(prevAudio, c.AudioDir)
		}
		return err
	}
	// 成功：删掉旧目录（content.db 备份已在 backups/）
	if hadContent {
		_ = os.RemoveAll(prevContent)
	}
	if hadAudio {
		_ = os.RemoveAll(prevAudio)
	}
	return nil
}

// ---------- 下载与校验 ----------

func (c *Config) download(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "tilo-server-content-updater")
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		_ = os.Remove(dest)
		return err
	}
	return f.Close()
}

type upstreamItem struct {
	Path   string `json:"path"`
	Sha256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// readUpstreamAudioManifest 读上游 PUBLIC_MANIFEST.json，返回 uk/us 音频期望表（key = "uk/x.mp3"）。
func readUpstreamAudioManifest(path string) (map[string]upstreamItem, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m struct {
		Items []upstreamItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	out := make(map[string]upstreamItem)
	for _, it := range m.Items {
		const prefix = "public/atlas/audio/"
		if !strings.HasPrefix(it.Path, prefix) {
			continue
		}
		rel := strings.TrimPrefix(it.Path, prefix)
		parts := strings.SplitN(rel, "/", 2)
		if len(parts) != 2 || (parts[0] != "uk" && parts[0] != "us") || !strings.HasSuffix(parts[1], ".mp3") {
			continue
		}
		out[rel] = it
	}
	if len(out) == 0 {
		return nil, errors.New("上游 manifest 中没有 uk/us 音频条目")
	}
	return out, nil
}

// fetchAudioFromArchive 流式下载上游 tarball，只解出 public/atlas/audio/{uk,us}/*.mp3，
// 写入 destDir/{uk,us}/，返回 map["uk/x.mp3"]=sha256（hex）。
func (c *Config) fetchAudioFromArchive(ctx context.Context, url, destDir string) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tilo-server-content-updater")
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	got := make(map[string]string, 14596)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		idx := strings.Index(hdr.Name, "/public/atlas/audio/")
		if idx < 0 {
			continue
		}
		rel := hdr.Name[idx+len("/public/atlas/audio/"):]
		parts := strings.SplitN(rel, "/", 2)
		if len(parts) != 2 || (parts[0] != "uk" && parts[0] != "us") {
			continue
		}
		name := parts[1]
		if strings.Contains(name, "/") || !strings.HasSuffix(name, ".mp3") {
			continue
		}
		dir := filepath.Join(destDir, parts[0])
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		dst, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		if _, err := io.Copy(io.MultiWriter(dst, h), tr); err != nil {
			dst.Close()
			return nil, err
		}
		if err := dst.Close(); err != nil {
			return nil, err
		}
		got[rel] = hex.EncodeToString(h.Sum(nil))
	}
	return got, nil
}

// verifyAudio 全量校验：上游 manifest 里每个 uk/us 文件都必须解出且 sha256 一致，数量相等。
func verifyAudio(expected map[string]upstreamItem, got map[string]string) error {
	if len(expected) != len(got) {
		return fmt.Errorf("音频数量不一致：上游 manifest %d，解包 %d", len(expected), len(got))
	}
	bad := 0
	for rel, it := range expected {
		sum, ok := got[rel]
		if !ok {
			bad++
			if bad <= 5 {
				return fmt.Errorf("缺少音频：%s", rel)
			}
			continue
		}
		if sum != it.Sha256 {
			bad++
			if bad <= 5 {
				return fmt.Errorf("音频 sha256 不一致：%s", rel)
			}
		}
	}
	return nil
}

// ---------- 数据库操作 ----------

func escapeSQLPath(p string) string {
	return strings.ReplaceAll(p, "'", "''")
}

// vacuumInto 用 VACUUM INTO 从运行库产出快照（单文件、无 WAL、含 users/progress）。
func vacuumInto(db *sql.DB, dest string) error {
	_ = os.Remove(dest)
	_, err := db.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, escapeSQLPath(dest)))
	return err
}

func tableCounts(db *sql.DB) (words, sentences, lessons int) {
	_ = db.QueryRow(`SELECT (SELECT COUNT(*) FROM words), (SELECT COUNT(*) FROM sentences), (SELECT COUNT(*) FROM lessons)`).
		Scan(&words, &sentences, &lessons)
	return
}

// applyContentTables 把 stagingDB 的内容四表替换进运行库（单事务、保留用户表）。
func applyContentTables(db *sql.DB, stagingDB string) error {
	_, err := db.Exec(fmt.Sprintf(`ATTACH DATABASE '%s' AS stg`, escapeSQLPath(stagingDB)))
	if err != nil {
		return err
	}
	detach := func() { _, _ = db.Exec(`DETACH DATABASE stg`) }
	tx, err := db.Begin()
	if err != nil {
		detach()
		return err
	}
	defer tx.Rollback()
	stmts := []string{
		`DELETE FROM lemma_index`,
		`DELETE FROM sentences`,
		`DELETE FROM words`,
		`DELETE FROM lessons`,
		`DELETE FROM sqlite_sequence WHERE name IN ('sentences','lessons')`,
		`INSERT INTO words (id,w,uk_ipa,us_ipa,senses_json,collocations_json,family_json,tip,cefr,topic)
			SELECT id,w,uk_ipa,us_ipa,senses_json,collocations_json,family_json,tip,cefr,topic FROM stg.words`,
		`INSERT INTO lessons (id,code,title,cefr,topic,order_idx,sentence_count)
			SELECT id,code,title,cefr,topic,order_idx,sentence_count FROM stg.lessons`,
		`INSERT INTO sentences (id,en,zh,source_word_id,cefr,topic,len_words,audio_ref,lesson_id,lesson_order)
			SELECT id,en,zh,source_word_id,cefr,topic,len_words,audio_ref,lesson_id,lesson_order FROM stg.sentences`,
		`INSERT INTO lemma_index (surface,word_id) SELECT surface,word_id FROM stg.lemma_index`,
	}
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			detach()
			return fmt.Errorf("%s: %w", firstLine(s), err)
		}
	}
	if err := tx.Commit(); err != nil {
		detach()
		return err
	}
	detach()
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		return s[:i]
	}
	return s
}

// ---------- 差异与报告 ----------

func audioHashMapFromManifest(path string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var m struct {
		Audio struct {
			Files []struct {
				Path   string `json:"path"`
				Sha256 string `json:"sha256"`
			} `json:"files"`
		} `json:"audio"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return out
	}
	for _, f := range m.Audio.Files {
		out[f.Path] = f.Sha256
	}
	return out
}

func stringSet(db *sql.DB, query string, args ...any) map[string]bool {
	out := map[string]bool{}
	rows, err := db.Query(query, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err == nil {
			out[s] = true
		}
	}
	return out
}

func diffWordSets(oldDB *sql.DB, stagingDB *sql.DB) (added, removed []string) {
	oldSet := stringSet(oldDB, `SELECT id FROM words`)
	newSet := stringSet(stagingDB, `SELECT id FROM words`)
	for id := range newSet {
		if !oldSet[id] {
			added = append(added, id)
		}
	}
	for id := range oldSet {
		if !newSet[id] {
			removed = append(removed, id)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return
}

func diffSentenceSets(oldDB *sql.DB, stagingDB *sql.DB) (added, removed []string) {
	oldSet := stringSet(oldDB, `SELECT en FROM sentences`)
	newSet := stringSet(stagingDB, `SELECT en FROM sentences`)
	for en := range newSet {
		if !oldSet[en] {
			added = append(added, en)
		}
	}
	for en := range oldSet {
		if !newSet[en] {
			removed = append(removed, en)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return
}

func renderReport(now time.Time, commit string, res Result, wordsAdded, wordsRemoved, sentAdded, sentRemoved []string, oldAudio, newAudio map[string]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 内容更新报告 %s\n\n", now.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- 上游仓库：%s，commit `%s`（main）\n", "designfuchen/word-atlas", commit)
	fmt.Fprintf(&b, "- 内容版本：`%s` → `%s`\n", res.OldVersion, res.NewVersion)
	fmt.Fprintf(&b, "- 规模：词 %d → %d（+%d/-%d），句 %d → %d（+%d/-%d），课 %d → %d\n",
		res.WordsOld, res.WordsNew, len(wordsAdded), len(wordsRemoved),
		res.SentencesOld, res.SentencesNew, len(sentAdded), len(sentRemoved),
		res.LessonsOld, res.LessonsNew)
	fmt.Fprintf(&b, "- 音频：+%d / -%d / ~%d（共 %d 个）\n", res.AudioAdded, res.AudioRemoved, res.AudioChanged, len(newAudio))
	if res.BackupDir != "" {
		fmt.Fprintf(&b, "- 旧内容备份：`%s`\n", res.BackupDir)
	}
	fmt.Fprintf(&b, "- 说明：按上游删除执行（无软保留）；用户进度按 word id / 句文内容指纹关联，不受课程重排影响\n\n")

	writeList := func(title string, items []string, max int) {
		fmt.Fprintf(&b, "## %s（%d）\n\n", title, len(items))
		for i, it := range items {
			if i >= max {
				fmt.Fprintf(&b, "- …其余 %d 条略\n", len(items)-max)
				break
			}
			fmt.Fprintf(&b, "- %s\n", it)
		}
		if len(items) == 0 {
			b.WriteString("（无）\n")
		}
		b.WriteString("\n")
	}
	writeList("新增词", wordsAdded, 50)
	writeList("删除词（上游已移除）", wordsRemoved, 50)
	writeList("新增句", sentAdded, 20)
	writeList("删除句（上游已移除）", sentRemoved, 20)

	var audioAdded, audioRemoved, audioChanged []string
	for p, nh := range newAudio {
		oh, ok := oldAudio[p]
		switch {
		case !ok:
			audioAdded = append(audioAdded, p)
		case oh != nh:
			audioChanged = append(audioChanged, p)
		}
	}
	for p := range oldAudio {
		if _, ok := newAudio[p]; !ok {
			audioRemoved = append(audioRemoved, p)
		}
	}
	sort.Strings(audioAdded)
	sort.Strings(audioRemoved)
	sort.Strings(audioChanged)
	writeList("新增音频", audioAdded, 20)
	writeList("删除音频（上游已移除）", audioRemoved, 20)
	writeList("变更音频（sha256 变化）", audioChanged, 20)
	return b.String()
}

// appendLogLine 向 data/updates/UPDATE_LOG.md 追加一行记录。
func (c *Config) appendLogLine(now time.Time, commit string, res Result, result, reportPath string) error {
	if err := os.MkdirAll(c.UpdatesDir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(c.UpdatesDir, "UPDATE_LOG.md")
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		head := "# 内容更新记录\n\n| 时间(UTC) | 上游 commit | 内容版本 | 词/句/课 | 音频 | 结果 | 报告 |\n|---|---|---|---|---|---|---|\n"
		if err := os.WriteFile(p, []byte(head), 0o644); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	rep := ""
	if reportPath != "" {
		rep = filepath.Base(reportPath)
	} else if result == "up-to-date" {
		rep = "-"
	}
	line := fmt.Sprintf("| %s | `%s` | %s → %s | %d/%d/%d → %d/%d/%d | +%d -%d ~%d | %s | %s |\n",
		now.UTC().Format(time.RFC3339), short(commit), res.OldVersion, res.NewVersion,
		res.WordsOld, res.SentencesOld, res.LessonsOld, res.WordsNew, res.SentencesNew, res.LessonsNew,
		res.AudioAdded, res.AudioRemoved, res.AudioChanged, result, rep)
	if _, err := f.WriteString(line); err != nil {
		return err
	}
	return nil
}

// ---------- 工具 ----------

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// pruneBackups 只保留最近 keep 份备份（按目录 mtime）。
func pruneBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		name string
		mod  time.Time
	}
	var items []item
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, item{e.Name(), info.ModTime()})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.After(items[j].mod) })
	for i := keep; i < len(items); i++ {
		_ = os.RemoveAll(filepath.Join(dir, items[i].name))
	}
}

// StartScheduler 启动定时检查：每天 at（HH:MM，本地时区）触发，受 everyDays 间隔约束。
// 仅在配置了 TILO_CONTENT_AUTO_UPDATE 时由 main 调用。
func (c *Config) StartScheduler(ctx context.Context, db *sql.DB, at string, everyDays int) error {
	hh, mm, err := ParseHHMM(at)
	if err != nil {
		return err
	}
	if everyDays < 1 {
		everyDays = 1
	}
	go func() {
		c.logf("content update: scheduler enabled (every %d day(s) at %02d:%02d %s, upstream %s)",
			everyDays, hh, mm, c.now().Location(), c.Repo)
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		lastRunDate := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := c.now()
				if now.Hour() != hh || now.Minute() != mm {
					continue
				}
				date := now.Format("2006-01-02")
				if lastRunDate == date {
					continue
				}
				lastRunDate = date
				if !c.due(now, everyDays) {
					c.logf("content update: everyDays=%d not reached, skip today", everyDays)
					continue
				}
				res, err := c.Update(ctx, db, false)
				if err != nil {
					c.logf("content update: scheduled run failed: %v", err)
				} else if res.Updated {
					c.logf("content update: scheduled run updated content %s -> %s", res.OldVersion, res.NewVersion)
				} else {
					c.logf("content update: scheduled run finished (no change)")
				}
			}
		}
	}()
	return nil
}

// due 判断距上次检查是否已达 everyDays 天（按本地日期）。
func (c *Config) due(now time.Time, everyDays int) bool {
	st := c.LoadState()
	if st.LastCheckDate == "" {
		return true
	}
	last, err := time.ParseInLocation("2006-01-02", st.LastCheckDate, now.Location())
	if err != nil {
		return true
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return int(today.Sub(last).Hours()/24) >= everyDays
}

// ParseHHMM 解析 "HH:MM"。
func ParseHHMM(s string) (int, int, error) {
	var hh, mm int
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &hh, &mm); err != nil {
		return 0, 0, fmt.Errorf("invalid time %q (want HH:MM)", s)
	}
	if hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, 0, fmt.Errorf("invalid time %q (want HH:MM)", s)
	}
	return hh, mm, nil
}
