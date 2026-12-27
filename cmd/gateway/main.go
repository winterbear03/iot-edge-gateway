package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/winterbear03/iot-edge-gateway/internal/api"
	"github.com/winterbear03/iot-edge-gateway/internal/config"
	"github.com/winterbear03/iot-edge-gateway/internal/daemon"
)

//go:embed web/*
var webFiles embed.FS

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	dm, err := daemon.NewManager(cfg)
	if err != nil {
		log.Fatalf("初始化网关失败: %v", err)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	if err := dm.Start(ctx); err != nil {
		log.Fatalf("启动网关失败: %v", err)
	}

	r := gin.Default()

	// API 路由
	r.GET("/api/health", api.HealthHandler)

	// 前端静态文件（Vue 构建产物在 web 目录中）
	distFS, err := fs.Sub(webFiles, "web")
	if err != nil {
		log.Fatalf("嵌入前端文件失败: %v", err)
	}

	// 静态资源（/assets/* 请求）
	r.GET("/assets/*filepath", gin.WrapH(http.FileServer(http.FS(distFS))))

	// SPA 回退：所有其他路径返回 index.html
	r.NoRoute(func(c *gin.Context) {
		data, err := fs.ReadFile(distFS, "index.html")
		if err != nil {
			c.String(http.StatusNotFound, "Not Found")
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", data)
	})

	// 启动 HTTP 服务
	server := &http.Server{Addr: fmt.Sprintf(":%d", cfg.Server.Port), Handler: r}
	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("网关 HTTP 服务已启动，监听端口 %d", cfg.Server.Port)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-serverErrors:
		if err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP 服务异常退出: %v", err)
		}
	}

	log.Println("正在关闭网关...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("关闭 HTTP 服务失败: %v", err)
	}
	dm.Stop()
	log.Println("网关已退出")
}
