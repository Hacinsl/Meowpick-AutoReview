package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

type config struct {
	Uuid             string `json:"uuid"`
	SsoServerAPIBase string `json:"ssoServerAPIBase"`
	DsAPIBase        string `json:"dsAPIBase"`
	DsAPIKey         string `json:"dsAPIKey"`
	MeowAPIBase      string `json:"meowAPIBase"`
	MeowAPIKey       string `json:"meowAPIKey"`
}

// writeConfigSchema writes an empty config template so the user can fill it in.
func writeConfigSchema() error {
	data, err := json.MarshalIndent(&config{}, "", "    ")
	if err != nil {
		return fmt.Errorf("Failed to marshal config schema: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile("config.json", data, 0600); err != nil {
		return fmt.Errorf("Failed to write config schema: %w", err)
	}
	return nil
}

func getConfig() (*config, error) {
	data, err := os.ReadFile("config.json")
	if err != nil {
		if os.IsNotExist(err) {
			if werr := writeConfigSchema(); werr != nil {
				return nil, werr
			}
			return nil, fmt.Errorf("Config file config.json not found, an empty schema has been written, please fill in your configuration")
		}
		return nil, fmt.Errorf("Failed to read config file: %w", err)
	}

	if len(bytes.TrimSpace(data)) == 0 {
		if werr := writeConfigSchema(); werr != nil {
			return nil, werr
		}
		return nil, fmt.Errorf("Config file config.json is empty, an empty schema has been written, please fill in your configuration")
	}

	conf := &config{}
	if err := json.Unmarshal(data, conf); err != nil {
		return nil, fmt.Errorf("Failed to unmarshal config: %w", err)
	}

	return conf, nil
}
