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

type MysqlConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Database string `yaml:"database"`
}

type EmbeddingConfig struct {
	BaseURL string `yaml:"base_url"`
	APIKey  string `yaml:"api_key"`
	Model   string `yaml:"model"`
}

type QdrantConfig struct {
	Host       string `yaml:"host"`
	Port       int    `yaml:"port"`
	Collection string `yaml:"collection"`
}

type Config struct {
	XLSX      string          `yaml:"xlsx"`
	Neo4j     Neo4jConfig     `yaml:"neo4j"`
	Mysql     MysqlConfig     `yaml:"mysql"`
	Embedding EmbeddingConfig `yaml:"embedding"`
	Qdrant    QdrantConfig    `yaml:"qdrant"`
}

func Load(path string) (Config, error) {
	var c Config
	data, err := os.ReadFile(path)
	if err != nil {
		return c, fmt.Errorf("读取配置 %s 失败: %w", path, err)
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
	if c.Mysql.Host == "" {
		c.Mysql.Host = "127.0.0.1"
	}
	if c.Mysql.Port == 0 {
		c.Mysql.Port = 3306
	}
	if c.Mysql.User == "" {
		c.Mysql.User = "root"
	}
	if c.Mysql.Database == "" {
		c.Mysql.Database = "virtue-graph"
	}
	if c.Qdrant.Host == "" {
		c.Qdrant.Host = "127.0.0.1"
	}
	if c.Qdrant.Port == 0 {
		c.Qdrant.Port = 6334
	}
	if c.Qdrant.Collection == "" {
		c.Qdrant.Collection = "virtue-graph"
	}
	return c, nil
}
