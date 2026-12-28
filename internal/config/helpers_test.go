package config

import (
	"path/filepath"

	appconfig "github.com/monbooru/moncore/app/config"
)

func LoadWithDefaults(path string, seed func(*Config)) (*Config, error) {
	return file.Load(path, "", seed)
}

func LoadPortable(path string, seed func(*Config)) (*Config, error) {
	return file.Load(path, filepath.Dir(path), seed)
}

func Save(cfg *Config, path string) error { return file.Save(cfg, path) }

func NewProvider(cfg *Config) *appconfig.Provider[Config] { return file.Provider(cfg) }
