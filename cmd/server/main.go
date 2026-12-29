package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/auth"
	"github.com/BlackWacth/tilo-server/internal/errs"
	"github.com/BlackWacth/tilo-server/internal/sentence"
	"github.com/BlackWacth/tilo-server/internal/store"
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
	// 认证路由组：JWT 中间件包裹（M2 起 word/sentence 需登录）
	wordH := word.NewHandler(db)
	sentenceH := sentence.NewHandler(db)
	authed := func(h http.HandlerFunc) http.Handler {
		return api.JWTMiddleware([]byte(jwtSecret), h)
	}
	mux.Handle("GET /api/v1/words/{id}", authed(wordH.Get))
	mux.Handle("GET /api/v1/lookup", authed(wordH.Lookup))
	mux.Handle("GET /api/v1/sentences", authed(sentenceH.List))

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
