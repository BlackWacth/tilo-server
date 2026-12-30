package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/auth"
	"github.com/BlackWacth/tilo-server/internal/content"
	"github.com/BlackWacth/tilo-server/internal/errs"
	"github.com/BlackWacth/tilo-server/internal/etl"
	"github.com/BlackWacth/tilo-server/internal/lesson"
	"github.com/BlackWacth/tilo-server/internal/sentence"
	"github.com/BlackWacth/tilo-server/internal/store"
	progresssync "github.com/BlackWacth/tilo-server/internal/sync"
	"github.com/BlackWacth/tilo-server/internal/updater"
	"github.com/BlackWacth/tilo-server/internal/version"
	"github.com/BlackWacth/tilo-server/internal/word"
)

func main() {
	// 子命令：同一个二进制既是服务端，也内置 ETL 与内容更新能力（不依赖外部工具链）
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "etl":
			runETL(os.Args[2:])
			return
		case "update-content":
			runUpdateContent(os.Args[2:])
			return
		case "version", "-version", "--version":
			fmt.Println(version.Version)
			return
		}
	}

	addr := os.Getenv("TILO_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	dbPath := os.Getenv("TILO_DB_PATH")
	if dbPath == "" {
		dbPath = "data/tilo.db"
	}
	jwtSecret := os.Getenv("TILO_JWT_SECRET")
	if jwtSecret == "" {
		jwtSecret = "dev-secret-change-me"
		log.Println("WARNING: TILO_JWT_SECRET not set, using dev secret")
	}

	db, err := store.Open(dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	svc := auth.NewService(store.NewUserRepo(db), store.NewTokenRepo(db), []byte(jwtSecret))
	h := auth.NewHandler(svc)

	// 路由注册集中在 main；各模块新增路由在此追加。
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		api.WriteOK(w, http.StatusOK, map[string]string{"status": "ok", "version": version.Version})
	})
	mux.HandleFunc("POST /api/v1/auth/register", h.Register)
	mux.HandleFunc("POST /api/v1/auth/login", h.Login)
	mux.HandleFunc("POST /api/v1/auth/refresh", h.Refresh)
	mux.HandleFunc("POST /api/v1/auth/logout", h.Logout)
	// 认证路由组：JWT 中间件包裹
	wordH := word.NewHandler(db)
	sentenceH := sentence.NewHandler(db)
	lessonH := lesson.NewHandler(db)
	syncH := progresssync.NewHandler(db)
	contentH := content.Load(filepath.Dir(dbPath))
	authed := func(h http.HandlerFunc) http.Handler {
		return api.JWTMiddleware([]byte(jwtSecret), h)
	}
	mux.Handle("GET /api/v1/words/{id}", authed(wordH.Get))
	mux.Handle("GET /api/v1/lookup", authed(wordH.Lookup))
	mux.Handle("GET /api/v1/sentences", authed(sentenceH.List))
	// M3：课程规划 + 内容包版本（JWT）
	mux.Handle("GET /api/v1/lessons", authed(lessonH.List))
	mux.Handle("GET /api/v1/lessons/{code}/sentences", authed(lessonH.Sentences))
	mux.Handle("GET /api/v1/content/version", authed(contentH.Version))
	mux.Handle("GET /api/v1/content/manifest", authed(contentH.Manifest))
	// M4：学情同步（JWT）——进度快照批量推送 + rev 游标增量拉取
	mux.Handle("POST /api/v1/sync/progress", authed(syncH.Push))
	mux.Handle("GET /api/v1/sync/progress", authed(syncH.Pull))
	// M3 静态资产公开路由（无 JWT）：immutable 缓存与鉴权头互斥，资产本身公开
	mux.Handle("GET /audio/{kind}/{file}", http.HandlerFunc(contentH.Audio))
	mux.Handle("GET /content/db", http.HandlerFunc(contentH.DB))
	mux.Handle("GET /content/audio-pron.zip", http.HandlerFunc(contentH.PronPack))

	// 未匹配路由统一返回 JSON 信封 404
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		api.WriteError(w, errs.ErrNotFound)
	})

	// 内置内容自动更新：部署本服务即可用，只需配置启用与时间（docs/CONTENT_UPDATE.md）
	ctx, cancelBg := context.WithCancel(context.Background())
	defer cancelBg()
	startContentScheduler(ctx, dbPath, db, contentH)

	srv := &http.Server{
		Addr:              addr,
		Handler:           api.WithRecovery(api.WithLogging(mux)),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("tilo-server %s listening on %s", version.Version, addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	cancelBg()
	ctxShutdown, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	_ = srv.Shutdown(ctxShutdown)
	log.Println("tilo-server stopped")
}

// startContentScheduler 按环境变量启动内容自动更新定时器：
//
//	TILO_CONTENT_AUTO_UPDATE=1        启用（默认关闭）
//	TILO_CONTENT_UPDATE_AT=04:30      每天触发时刻（服务器本地时区 HH:MM）
//	TILO_CONTENT_UPDATE_EVERY_DAYS=1  最小检查间隔天数（默认 1）
//	TILO_CONTENT_REPO=owner/repo      上游仓库（默认 designfuchen/word-atlas）
//
// 状态文件 data/content_state.json 记录最近检查/更新时间与上游 commit。
func startContentScheduler(ctx context.Context, dbPath string, db *sql.DB, contentH *content.Handler) {
	if !envBool("TILO_CONTENT_AUTO_UPDATE") {
		return
	}
	cfg := contentUpdaterConfig(dbPath)
	cfg.Reload = contentH.Reload
	at := os.Getenv("TILO_CONTENT_UPDATE_AT")
	if at == "" {
		at = "04:30"
	}
	everyDays := 1
	if raw := os.Getenv("TILO_CONTENT_UPDATE_EVERY_DAYS"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 {
			everyDays = v
		} else {
			log.Printf("content update: invalid TILO_CONTENT_UPDATE_EVERY_DAYS=%q, use 1", raw)
		}
	}
	if err := cfg.StartScheduler(ctx, db, at, everyDays); err != nil {
		log.Printf("content update: scheduler disabled: %v", err)
	}
}

func contentUpdaterConfig(dbPath string) *updater.Config {
	cfg := updater.DefaultConfig(dbPath)
	if repo := os.Getenv("TILO_CONTENT_REPO"); repo != "" {
		cfg.Repo = repo
	}
	return cfg
}

func envBool(key string) bool {
	v := os.Getenv(key)
	if v == "1" {
		return true
	}
	b, _ := strconv.ParseBool(v)
	return b
}

// runETL 子命令：tilo-server etl -source ... -db ... -content-dir ... -with-audio
// 与 cmd/etl 等价；部署后的机器无需 Go 工具链也能重建内容包。
func runETL(args []string) {
	fs := flag.NewFlagSet("etl", flag.ExitOnError)
	source := fs.String("source", "data/word-atlas.json", "word-atlas.json 路径")
	dbPath := fs.String("db", "data/tilo.db", "SQLite 数据库路径（音频目录取同目录 audio/）")
	withAudio := fs.Bool("with-audio", false, "接入 data/audio/{uk,us} 生成 manifest 与 pron.zip")
	contentDir := fs.String("content-dir", "data/content", "内容包输出目录")
	lessonSize := fs.Int("lesson-size", 10, "每课句数")
	_ = fs.Parse(args)
	res, err := etl.Run(*dbPath, *source, *contentDir, etl.Options{LessonSize: *lessonSize, WithAudio: *withAudio})
	if err != nil {
		log.Fatalf("etl: %v", err)
	}
	log.Printf("etl: words=%d sentences=%d lessons=%d version=%s db=%d bytes audio=%d files packs=%d",
		res.Words, res.Sentences, res.Lessons, res.Pack.Version, res.Pack.DBSize, res.Pack.AudioFiles, res.Pack.Packs)
}

// runUpdateContent 子命令：检查/执行一次内容更新（服务运行中建议用自动定时器；本命令用于手动触发或排查）。
// 用法：tilo-server update-content [--check] [--force] [-db data/tilo.db]
func runUpdateContent(args []string) {
	fs := flag.NewFlagSet("update-content", flag.ExitOnError)
	check := fs.Bool("check", false, "只检查上游是否有更新，不下载不修改")
	force := fs.Bool("force", false, "即使上游 commit 未变也强制重建")
	dbFlag := fs.String("db", "", "SQLite 数据库路径（默认取 TILO_DB_PATH 或 data/tilo.db）")
	_ = fs.Parse(args)

	dbPath := *dbFlag
	if dbPath == "" {
		dbPath = os.Getenv("TILO_DB_PATH")
	}
	if dbPath == "" {
		dbPath = "data/tilo.db"
	}
	cfg := contentUpdaterConfig(dbPath)
	ctx := context.Background()
	if *check {
		commit, changed, err := cfg.Check(ctx)
		if err != nil {
			log.Fatalf("update-content: check: %v", err)
		}
		out := map[string]any{
			"upstream_commit": commit,
			"changed":         changed,
			"current_version": cfg.CurrentVersion(),
			"state_version":   cfg.LoadState().ContentVersion,
		}
		raw, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(raw))
		return
	}
	db, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("update-content: open db: %v", err)
	}
	defer db.Close()
	res, err := cfg.Update(ctx, db, *force)
	if err != nil {
		log.Fatalf("update-content: %v", err)
	}
	raw, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(raw))
}
