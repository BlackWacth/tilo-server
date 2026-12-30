package updater

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BlackWacth/tilo-server/internal/etl"
	"github.com/BlackWacth/tilo-server/internal/store"
)

type audioFixture struct {
	name    string // uk/x.mp3
	content string
}

func makeTarGz(t *testing.T, sha string, files []audioFixture) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		p := "word-atlas-" + sha + "/public/atlas/audio/" + f.name
		hdr := &tar.Header{Name: p, Size: int64(len(f.content)), Typeflag: tar.TypeReg, Mode: 0o644}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	// 混入非音频文件，确认会被忽略
	_ = tw.WriteHeader(&tar.Header{Name: "word-atlas-" + sha + "/README.md", Size: 2, Typeflag: tar.TypeReg, Mode: 0o644})
	_, _ = tw.Write([]byte("hi"))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makePublicManifest(t *testing.T, files []audioFixture) []byte {
	t.Helper()
	type item struct {
		Path   string `json:"path"`
		Bytes  int64  `json:"bytes"`
		Sha256 string `json:"sha256"`
	}
	var items []item
	for _, f := range files {
		sum := sha256.Sum256([]byte(f.content))
		items = append(items, item{
			Path:   "public/atlas/audio/" + f.name,
			Bytes:  int64(len(f.content)),
			Sha256: hex.EncodeToString(sum[:]),
		})
	}
	// 下游 manifest 里还有非音频条目（ex/ex2/插画等），流水线应忽略
	items = append(items, item{Path: "public/atlas/audio/ex/library.mp3", Bytes: 3, Sha256: strings.Repeat("0", 64)})
	raw, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestUpdatePipeline(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	dbPath := filepath.Join(dataDir, "tilo.db")
	for _, d := range []string{filepath.Join(dataDir, "audio", "uk"), filepath.Join(dataDir, "audio", "us")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	oldAtlas := `[
	  {"id":"library","w":"library","uk":"/a/","us":"/a/","senses":[{"pos":"n.","zh":"图书馆","en":"place"}],"ex":[{"en":"I like the library.","zh":"我喜欢图书馆。"}],"cefr":"a1","topic":"education"},
	  {"id":"oldword","w":"oldword","uk":"/c/","us":"/c/","senses":[],"ex":[{"en":"Old sentence here.","zh":"旧句。"}],"cefr":"a1","topic":"education"}
	]`
	newAtlas := `[
	  {"id":"library","w":"library","uk":"/a/","us":"/a/","senses":[{"pos":"n.","zh":"图书馆","en":"place"}],"ex":[{"en":"I like the library.","zh":"我喜欢图书馆。"}],"cefr":"a1","topic":"education"},
	  {"id":"desk","w":"desk","uk":"/d/","us":"/d/","senses":[{"pos":"n.","zh":"书桌","en":"table"}],"ex":[{"en":"A desk is here.","zh":"这里有一张书桌。"}],"cefr":"a1","topic":"education"}
	]`
	oldAtlasPath := filepath.Join(root, "old-atlas.json")
	if err := os.WriteFile(oldAtlasPath, []byte(oldAtlas), 0o644); err != nil {
		t.Fatal(err)
	}

	// 初始内容包（旧版）
	oldAudio := map[string]string{
		"uk/library.mp3": "L1-uk", "us/library.mp3": "L1-us",
		"uk/oldword.mp3": "OW-uk", "us/oldword.mp3": "OW-us",
	}
	for rel, content := range oldAudio {
		if err := os.WriteFile(filepath.Join(dataDir, "audio", rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	initRes, err := etl.Run(dbPath, oldAtlasPath, filepath.Join(dataDir, "content"), etl.Options{WithAudio: true, LessonSize: 10})
	if err != nil {
		t.Fatalf("initial etl: %v", err)
	}
	oldVer := initRes.Pack.Version
	if oldVer == "" {
		t.Fatal("empty initial version")
	}

	// 用户数据（验证更新后用户表/进度保留，孤儿进度保留）
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO users(username,password_hash,created_at,updated_at) VALUES('tester','x','2026-12-30T00:00:00Z','2026-12-30T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO progress(user_id,item_type,item_id,fsrs_state,read_scores,deleted,updated_at,rev) VALUES(1,'word','oldword','{}','{}',0,'2026-12-30T00:00:00Z',1)`); err != nil {
		t.Fatal(err)
	}

	// 新上游：去掉 oldword，新增 desk，us/library 内容变化
	const newSha = "newsha1234567890"
	newFiles := []audioFixture{
		{"uk/library.mp3", "L1-uk"},
		{"us/library.mp3", "L1-us-V2"},
		{"uk/desk.mp3", "DESK-uk"},
		{"us/desk.mp3", "DESK-us"},
	}
	tarBytes := makeTarGz(t, newSha, newFiles)
	manifestBytes := makePublicManifest(t, newFiles)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/designfuchen/word-atlas/commits/main":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sha":"` + newSha + `"}`))
		case "/raw/designfuchen/word-atlas/" + newSha + "/data/word-atlas.json":
			_, _ = w.Write([]byte(newAtlas))
		case "/raw/designfuchen/word-atlas/" + newSha + "/PUBLIC_MANIFEST.json":
			_, _ = w.Write(manifestBytes)
		case "/codeload/designfuchen/word-atlas/tar.gz/" + newSha:
			_, _ = w.Write(tarBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := DefaultConfig(dbPath)
	cfg.APIBase = srv.URL
	cfg.RawBase = srv.URL + "/raw"
	cfg.CodeloadBase = srv.URL + "/codeload"
	cfg.Logf = func(string, ...any) {}
	reloaded := false
	cfg.Reload = func() error { reloaded = true; return nil }

	// Check：上游不同 → changed=true
	commit, changed, err := cfg.Check(context.Background())
	if err != nil || commit != newSha || !changed {
		t.Fatalf("Check = (%q,%v,%v), want (%q,true,nil)", commit, changed, err, newSha)
	}

	res, err := cfg.Update(context.Background(), db, false)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !res.Updated || !res.Changed {
		t.Fatalf("result not updated: %+v", res)
	}
	if res.OldVersion != oldVer || res.NewVersion == oldVer {
		t.Fatalf("version old=%s new=%s (initial %s)", res.OldVersion, res.NewVersion, oldVer)
	}
	if res.WordsOld != 2 || res.WordsNew != 2 || res.SentencesOld != 2 || res.SentencesNew != 2 {
		t.Fatalf("counts: %+v", res)
	}
	if res.AudioAdded != 2 || res.AudioRemoved != 2 || res.AudioChanged != 1 {
		t.Fatalf("audio diff: +%d -%d ~%d, want +2 -2 ~1", res.AudioAdded, res.AudioRemoved, res.AudioChanged)
	}
	if !reloaded {
		t.Fatal("Reload callback not called")
	}

	// 状态文件
	st := cfg.LoadState()
	if st.UpstreamCommit != newSha || st.ContentVersion != res.NewVersion || st.LastResult != "updated" || st.LastError != "" {
		t.Fatalf("state: %+v", st)
	}

	// 备份旧 content.db + manifest + db 快照
	for _, f := range []string{"content.db", "manifest.json", "tilo.db"} {
		if _, err := os.Stat(filepath.Join(res.BackupDir, f)); err != nil {
			t.Fatalf("backup missing %s: %v", f, err)
		}
	}
	if filepath.Base(res.BackupDir) != oldVer {
		t.Fatalf("backup dir = %s, want version %s", res.BackupDir, oldVer)
	}

	// 更新记录与差异报告
	if _, err := os.Stat(res.ReportPath); err != nil {
		t.Fatalf("report missing: %v", err)
	}
	logRaw, err := os.ReadFile(filepath.Join(dataDir, "updates", "UPDATE_LOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logRaw), newSha[:8]) || !strings.Contains(string(logRaw), "updated") {
		t.Fatalf("UPDATE_LOG.md missing row: %s", logRaw)
	}
	repRaw, _ := os.ReadFile(res.ReportPath)
	for _, want := range []string{"oldword", "desk", "删除词", "新增音频"} {
		if !strings.Contains(string(repRaw), want) {
			t.Fatalf("report missing %q:\n%s", want, repRaw)
		}
	}

	// 运行库内容表已替换：desk 在、oldword 不在；用户表与孤儿进度保留
	var cnt int
	_ = db.QueryRow(`SELECT COUNT(*) FROM words WHERE id='desk'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("desk in prod words = %d", cnt)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM words WHERE id='oldword'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("oldword still in prod words = %d", cnt)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM sentences WHERE en='A desk is here.'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("new sentence missing = %d", cnt)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM sentences WHERE en='Old sentence here.'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("removed sentence still present = %d", cnt)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM users WHERE username='tester'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("users lost = %d", cnt)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM progress WHERE item_id='oldword'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("orphan progress removed = %d", cnt)
	}
	// lessons 重建后 sentence_count 与句数一致
	_ = db.QueryRow(`SELECT COALESCE(SUM(sentence_count),0) FROM lessons`).Scan(&cnt)
	if cnt != 2 {
		t.Fatalf("lessons sentence_count sum = %d, want 2", cnt)
	}

	// 文件：manifest 新版本、音频目录整体替换（旧音频被移除、变更生效）
	rawMf, err := os.ReadFile(filepath.Join(dataDir, "content", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mf struct {
		Version string `json:"version"`
		Audio   struct {
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
		} `json:"audio"`
	}
	if err := json.Unmarshal(rawMf, &mf); err != nil {
		t.Fatal(err)
	}
	if mf.Version != res.NewVersion || len(mf.Audio.Files) != 4 {
		t.Fatalf("manifest version=%s audio=%d, want %s/4", mf.Version, len(mf.Audio.Files), res.NewVersion)
	}
	if b, _ := os.ReadFile(filepath.Join(dataDir, "audio", "us", "library.mp3")); string(b) != "L1-us-V2" {
		t.Fatalf("audio not replaced: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "audio", "uk", "oldword.mp3")); !os.IsNotExist(err) {
		t.Fatalf("removed audio still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "staging")); err == nil {
		if entries, _ := os.ReadDir(filepath.Join(dataDir, "staging")); len(entries) != 0 {
			t.Fatalf("staging not cleaned: %v", entries)
		}
	}

	// 再跑一次：upstream commit 相同 → up-to-date，不重建
	res2, err := cfg.Update(context.Background(), db, false)
	if err != nil {
		t.Fatalf("second Update: %v", err)
	}
	if res2.Updated || res2.Changed {
		t.Fatalf("second update should be no-op: %+v", res2)
	}
	if st2 := cfg.LoadState(); st2.LastResult != "up-to-date" {
		t.Fatalf("state after second update = %+v", st2)
	}
	commit2, changed2, err := cfg.Check(context.Background())
	if err != nil || commit2 != newSha || changed2 {
		t.Fatalf("Check after update = (%q,%v,%v)", commit2, changed2, err)
	}
}

// TestVerifyAudioRejectsBadChecksum 校验失败必须中止（不产生半成品）。
func TestVerifyAudioRejectsBadChecksum(t *testing.T) {
	expected := map[string]upstreamItem{"uk/a.mp3": {Path: "p", Sha256: "deadbeef", Bytes: 1}}
	if err := verifyAudio(expected, map[string]string{"uk/a.mp3": "not-deadbeef"}); err == nil {
		t.Fatal("want error on sha mismatch")
	}
	if err := verifyAudio(expected, nil); err == nil {
		t.Fatal("want error on missing files")
	}
	if err := verifyAudio(expected, map[string]string{"uk/a.mp3": "deadbeef"}); err != nil {
		t.Fatalf("valid case: %v", err)
	}
}

// TestParseHHMM 时间格式。
func TestParseHHMM(t *testing.T) {
	for _, ok := range []string{"04:30", "0:00", "23:59"} {
		if _, _, err := ParseHHMM(ok); err != nil {
			t.Fatalf("ParseHHMM(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "24:00", "12:60", "abc"} {
		if _, _, err := ParseHHMM(bad); err == nil {
			t.Fatalf("ParseHHMM(%q) want error", bad)
		}
	}
}

// 保证测试里 sql 包被使用（store.Open 返回 *sql.DB）
var _ *sql.DB
var _ = fmt.Sprintf
