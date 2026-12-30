package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/auth"
	"github.com/BlackWacth/tilo-server/internal/content"
	"github.com/BlackWacth/tilo-server/internal/errs"
	"github.com/BlackWacth/tilo-server/internal/lesson"
	"github.com/BlackWacth/tilo-server/internal/sentence"
	"github.com/BlackWacth/tilo-server/internal/store"
	progresssync "github.com/BlackWacth/tilo-server/internal/sync"
	"github.com/BlackWacth/tilo-server/internal/word"
)

func main() {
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
		api.WriteOK(w, http.StatusOK, map[string]string{"status": "ok"})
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

	srv := &http.Server{
		Addr:              addr,
		Handler:           api.WithRecovery(api.WithLogging(mux)),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		log.Printf("tilo-server listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	log.Println("tilo-server stopped")
}
