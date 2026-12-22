package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Uuid             string `json:"uuid"`
	SsoServerAPIBase string `json:"ssoServerAPIBase"`
	DsAPIBase        string `json:"dsAPIBase"`
	DsAPIKey         string `json:"dsAPIKey"`
	MeowAPIBase      string `json:"meowAPIBase"`
	MeowAPIKey       string `json:"meowAPIKey"`
}

// writeConfigSchema 写入空配置模板，供用户填写
func writeConfigSchema(path string) error {
	data, err := json.MarshalIndent(&Config{}, "", "    ")
	if err != nil {
		return fmt.Errorf("Failed to marshal config schema: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("Failed to write config schema: %w", err)
	}
	return nil
}

// LoadConfig 读取配置文件；文件不存在或为空时写出空配置模板并返回错误。
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			if werr := writeConfigSchema(path); werr != nil {
				return nil, werr
			}
			return nil, fmt.Errorf("Config file %s not found, an empty schema has been written, please fill in your configuration", path)
		}
		return nil, fmt.Errorf("Failed to read config file: %w", err)
	}

	if len(bytes.TrimSpace(data)) == 0 {
		if werr := writeConfigSchema(path); werr != nil {
			return nil, werr
		}
		return nil, fmt.Errorf("Config file %s is empty, an empty schema has been written, please fill in your configuration", path)
	}

	conf := &Config{}
	if err := json.Unmarshal(data, conf); err != nil {
		return nil, fmt.Errorf("Failed to unmarshal config: %w", err)
	}

	return conf, nil
}

// apiCredentials 校验并返回 API Key 与 API Base。
func (c *Config) apiCredentials() (apiKey, apiBase string, err error) {
	if c == nil {
		return "", "", fmt.Errorf("config is not loaded")
	}
	apiKey = strings.TrimSpace(c.DsAPIKey)
	if apiKey == "" {
		return "", "", fmt.Errorf("dsAPIKey is required")
	}
	apiBase = strings.TrimSpace(c.DsAPIBase)
	if apiBase == "" {
		return "", "", fmt.Errorf("dsAPIBase is required")
	}
	return apiKey, apiBase, nil
}

// versionedAPIBase 返回带 /v1 的 API 基地址。
// 支持 https://api.deepseek.com、https://api.deepseek.com/v1 等写法。
func (c *Config) versionedAPIBase() (apiKey, base string, err error) {
	apiKey, apiBase, err := c.apiCredentials()
	if err != nil {
		return "", "", err
	}
	base = strings.TrimRight(apiBase, "/")
	base = strings.TrimSuffix(base, "/chat/completions")
	base = strings.TrimRight(base, "/")
	if !strings.HasSuffix(strings.ToLower(base), "/v1") {
		base += "/v1"
	}
	return apiKey, base, nil
}

// Validate 校验主程序运行所需的全部配置字段。
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("config is not loaded")
	}
	required := []struct {
		name  string
		value string
	}{
		{"uuid", c.Uuid},
		{"ssoServerAPIBase", c.SsoServerAPIBase},
		{"dsAPIBase", c.DsAPIBase},
		{"dsAPIKey", c.DsAPIKey},
		{"meowAPIBase", c.MeowAPIBase},
		{"meowAPIKey", c.MeowAPIKey},
	}
	for _, field := range required {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("%s is required", field.name)
		}
	}
	return nil
}
