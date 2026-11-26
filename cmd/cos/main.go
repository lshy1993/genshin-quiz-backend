package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
	"go.uber.org/zap"

	"genshin-quiz/config"
	"genshin-quiz/internal/authkeys"
	"genshin-quiz/internal/cos"
	"genshin-quiz/internal/enum"
	"genshin-quiz/logger"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// ensureDatabase 在 DATABASE_URL 指向的库不存在时创建它（postgres 的 init.sql 只在首次初始化数据卷时执行）。
func ensureDatabase(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" {
		return errors.New("DATABASE_URL has no database name")
	}
	admin := *u
	admin.Path = "/postgres"
	db, err := sql.Open("postgres", admin.String())
	if err != nil {
		return err
	}
	defer db.Close()

	var exists bool
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	if _, err := db.Exec("CREATE DATABASE " + quoted); err != nil {
		return err
	}
	log.Printf("created database %s", name)
	return nil
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if d, err := time.ParseDuration(os.Getenv(key)); err == nil && d > 0 {
		return d
	}
	return fallback
}

// cos-service：Cosplay 活动聚合服务（SERVICE_MODE=cos）。
//
// 同一进程内同时提供公共 API / ICS 订阅 / Admin API 与定时抓取 Worker。
// DATABASE_URL 指向独立的 cos 库；USERS_DATABASE_URL 指向 auth-service 的用户库，
// 仅用于确认 token 持有者是否为管理员（users.user_role=1）。
func main() {
	ensureDB := flag.Bool("ensure-db", false, "create the cos database if it does not exist, then exit")
	flag.Parse()

	envStr := os.Getenv("ENVIRONMENT")
	if envStr == "" {
		envStr = string(enum.DEV)
	}
	switch enum.Environment(envStr) {
	case enum.DEV:
		if err := godotenv.Load(".env.dev"); err != nil {
			log.Printf("Warning: Error loading .env.dev file: %v", err)
		}
	case enum.TEST:
		if err := godotenv.Load(".env.test"); err != nil {
			log.Printf("Warning: Error loading .env.test file: %v", err)
		}
	}

	if *ensureDB {
		if err := ensureDatabase(os.Getenv("DATABASE_URL")); err != nil {
			log.Fatalf("ensure database: %v", err)
		}
		return
	}

	app := config.NewApp()
	defer sentry.Flush(2 * time.Second)
	defer logger.Sync()

	jwksURL := os.Getenv("AUTH_JWKS_URL")
	if jwksURL == "" {
		app.Logger.Fatal("AUTH_JWKS_URL is required")
	}
	usersURL := os.Getenv("USERS_DATABASE_URL")
	if usersURL == "" {
		app.Logger.Fatal("USERS_DATABASE_URL is required (database that holds auth-service users)")
	}
	usersDB, err := sql.Open("postgres", usersURL)
	if err != nil {
		app.Logger.Fatal("Failed to open users database", zap.Error(err))
	}
	usersDB.SetMaxOpenConns(5)
	defer usersDB.Close()

	authkeys.InitRemoteVerifier(jwksURL)

	allowPrivate, _ := strconv.ParseBool(os.Getenv("COS_ALLOW_PRIVATE_FETCH"))
	store := cos.NewStore(app.DB)
	fetcher := cos.NewFetcher(envDuration("COS_FETCH_TIMEOUT", 20*time.Second), allowPrivate)
	crawler := cos.NewCrawler(store, fetcher, app.Logger)
	scheduler := cos.NewScheduler(
		crawler, store, app.Logger,
		envDuration("COS_SCHEDULER_TICK", time.Minute),
		envDuration("COS_SOURCE_GAP", 5*time.Second),
	)
	server := cos.NewServer(store, crawler, usersDB, app.Logger, envOr("COS_UID_DOMAIN", "cos.moelink.site"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go scheduler.Run(ctx)

	srv := &http.Server{
		Addr:              app.Server.Host + ":" + app.Server.Port,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      120 * time.Second, // 立即抓取接口最长约 100 秒
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	app.Logger.Info("cos-service listening", zap.String("addr", srv.Addr))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		app.Logger.Fatal("server error", zap.Error(err))
	}
}
