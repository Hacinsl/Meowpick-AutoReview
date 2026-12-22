package main

import (
	"os"
	"strings"
	"testing"
)

// realTestConfig 为真实集成测试加载全局配置。
// 字段优先取自 config.json，仅在配置为空时用环境变量补齐，
// 这样测试与程序主体使用同一份配置。
// -short 模式或 config.json 不可读时跳过测试。
func realTestConfig(t *testing.T) *Config {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping real integration tests in short mode")
	}
	conf, err := LoadConfig("config.json")
	if err != nil {
		t.Skipf("skip real integration tests: %v", err)
	}

	conf.DsAPIBase = firstNonEmpty(conf.DsAPIBase, os.Getenv("DEEPSEEK_API_BASE"))
	conf.DsAPIKey = firstNonEmpty(conf.DsAPIKey, os.Getenv("DEEPSEEK_API_KEY"))
	conf.Uuid = firstNonEmpty(conf.Uuid, os.Getenv("BYYT_UUID"))
	conf.SsoServerAPIBase = firstNonEmpty(conf.SsoServerAPIBase, os.Getenv("BYYT_SSO_BASE"))
	conf.MeowAPIBase = firstNonEmpty(conf.MeowAPIBase, os.Getenv("MEOWPICK_API_BASE"))
	conf.MeowAPIKey = firstNonEmpty(conf.MeowAPIKey, os.Getenv("MEOWPICK_API_KEY"))
	if conf.DsAPIBase == "" {
		conf.DsAPIBase = "https://api.deepseek.com"
	}

	return conf
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
