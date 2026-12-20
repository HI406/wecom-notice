// 程序入口：加载配置、初始化数据库与各服务、启动 HTTP 服务并处理优雅退出。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // 内嵌时区数据库，确保 scratch 镜像中也能加载 Asia/Shanghai 等 IANA 时区

	"wecom-notice/internal/ai"
	"wecom-notice/internal/config"
	"wecom-notice/internal/httpapi"
	"wecom-notice/internal/media"
	"wecom-notice/internal/pipeline"
	"wecom-notice/internal/secure"
	"wecom-notice/internal/store"
	"wecom-notice/internal/webhook"
	"wecom-notice/internal/wecom"
)

// main 是程序入口。
//
// 参数：无。
// 返回值：无（启动失败时以非零状态码退出）。
func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg, err := config.Load()
	if err != nil {
		slog.Error("加载配置失败", "error", err)
		os.Exit(1)
	}
	slog.Info("启动消息中转站", "version", cfg.Version, "listen", cfg.ListenAddr, "data_dir", cfg.DataDir, "dev_mode", cfg.DevMode)
	if cfg.DevMode {
		slog.Warn("DEV_MODE 已开启：仅用于本地开发测试，生产环境请务必关闭（不设置 DEV_MODE）")
	}
	if cfg.SetupCodeGenerate {
		slog.Warn("未设置 SETUP_CODE，已自动生成一次性部署交接码，请妥善保存并在初始化页面输入", "setup_code", cfg.SetupCode)
	}

	box, err := secure.NewBox(cfg.AppSecretKey)
	if err != nil {
		slog.Error("初始化加密组件失败", "error", err)
		os.Exit(1)
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		slog.Error("初始化数据库失败", "error", err)
		os.Exit(1)
	}
	defer st.Close()

	// 确保默认机器人存在（首版单机器人，结构预留多机器人）。
	if _, err := st.EnsureDefaultBot(); err != nil {
		slog.Error("初始化默认机器人失败", "error", err)
		os.Exit(1)
	}

	wecomClient := wecom.NewClient(cfg.WecomAPIBase)
	hookSvc := webhook.NewService(st, config.WebhookRetryDelays(), 16)
	mediaSvc := media.New(cfg.DataDir, cfg.MediaMaxImageBytes)
	mediaSvc.SetLimits(cfg.MediaMaxFileBytes, cfg.MediaStorageMaxMB<<20)
	aiClient := ai.New(st, box)
	pl := pipeline.New(st, box, wecomClient, hookSvc, mediaSvc, aiClient, cfg.PublicBaseURL, 8, 1000)
	pl.Start()

	srv, err := httpapi.New(cfg, st, box, wecomClient, hookSvc, pl, mediaSvc, aiClient)
	if err != nil {
		slog.Error("初始化 HTTP 服务失败", "error", err)
		os.Exit(1)
	}
	srv.StartScheduler()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("HTTP 服务已启动", "addr", cfg.ListenAddr)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	stopCh := make(chan os.Signal, 1)
	signal.Notify(stopCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case sig := <-stopCh:
		slog.Info("收到退出信号，正在关闭服务", "signal", sig.String())
	case err := <-errCh:
		slog.Error("HTTP 服务异常退出", "error", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		slog.Error("关闭 HTTP 服务超时", "error", err)
	}
	srv.StopScheduler()
	pl.Stop()
	slog.Info("服务已安全退出")
}
