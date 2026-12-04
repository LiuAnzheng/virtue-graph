package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type Neo4jConfig struct {
	URI      string `yaml:"uri"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Database string `yaml:"database"`
}

type Config struct {
	XLSX  string      `yaml:"xlsx"`
	Neo4j Neo4jConfig `yaml:"neo4j"`
}

func Load(path string) (Config, error) {
	var c Config
	data, err := os.ReadFile(path)
	if err != nil {
		return c, fmt.Errorf("读取配置 %s 失败: %w(可从 config_example.yaml 复制一份）", path, err)
	}
	if err := yaml.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("解析配置 %s 失败: %w", path, err)
	}
	if c.XLSX == "" {
		c.XLSX = "docs/theme-corpus.xlsx"
	}
	if c.Neo4j.URI == "" {
		c.Neo4j.URI = "bolt://127.0.0.1:7687"
	}
	if c.Neo4j.User == "" {
		c.Neo4j.User = "neo4j"
	}
	if c.Neo4j.Database == "" {
		c.Neo4j.Database = "neo4j"
	}
	return c, nil
}
