package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds all configuration for the gpu-svc.
type Config struct {
	HTTPPort        int           `json:"httpPort"`
	ShutdownTimeout time.Duration `json:"shutdownTimeout"`
	OllamaURL       string        `json:"ollamaURL"`
	MetricsInterval time.Duration `json:"metricsInterval"`

	// Accelerator 指定 NPU 采集器类型：空/nvidia=默认模拟采集，ascend=华为昇腾（npu-smi）。
	Accelerator string `json:"accelerator"`

	// MySQL 持久化：开启后节点/负载状态写入 MySQL，重启可从数据库恢复；
	// 未配置时保持纯内存模式（与历史行为一致）。
	MySQLEnabled  bool   `json:"mysqlEnabled"`
	MySQLAddr     string `json:"mysqlAddr"`
	MySQLUser     string `json:"mysqlUser"`
	MySQLPassword string `json:"mysqlPassword"`
	MySQLDatabase string `json:"mysqlDatabase"`
	MySQLTLS      string `json:"mysqlTLS"` // false / true / skip-verify / <dsn>

	// OTel tracing settings.
	OTelEndpoint string `json:"otelEndpoint"` // OTLP gRPC collector address (empty = disabled)
	LogLevel     string `json:"logLevel"`     // debug, info, warn, error (default: info)
}

// Load returns a Config populated from environment variables with defaults.
func Load() *Config {
	return &Config{
		HTTPPort:        getEnvInt("GPU_SVC_HTTP_PORT", 8090),
		ShutdownTimeout: getEnvDuration("GPU_SVC_SHUTDOWN_TIMEOUT", 10*time.Second),
		OllamaURL:       getEnv("OLLAMA_URL", getEnv("GPU_SVC_OLLAMA_URL", "http://localhost:11434")),
		MetricsInterval: getEnvDuration("GPU_SVC_METRICS_INTERVAL", 30*time.Second),
		Accelerator:     getEnv("GPU_SVC_ACCELERATOR", ""),
		MySQLEnabled:    getEnvBool("GPU_SVC_MYSQL_ENABLED", false),
		MySQLAddr:       getEnv("GPU_SVC_MYSQL_ADDR", "127.0.0.1:3306"),
		MySQLUser:       getEnv("GPU_SVC_MYSQL_USER", "root"),
		MySQLPassword:   getEnv("GPU_SVC_MYSQL_PASSWORD", "rootpass"),
		MySQLDatabase:   getEnv("GPU_SVC_MYSQL_DATABASE", "opsmesh"),
		MySQLTLS:        getEnv("GPU_SVC_MYSQL_TLS", "skip-verify"),
		OTelEndpoint:    getEnv("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
		LogLevel:        getEnv("LOG_LEVEL", "info"),
	}
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getEnvBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func getEnvDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
