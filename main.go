package main

import (
	"context"
	"fmt"
	"log"

	"github.com/LiuAnzheng/virtue-graph-build/internal/config"
	"github.com/LiuAnzheng/virtue-graph-build/internal/neo4jstore"
	"github.com/LiuAnzheng/virtue-graph-build/internal/xlsxread"
)

const configPath = "config.yaml"

func main() {
	log.SetFlags(0)

	ctx := context.Background()

	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("%v", err)
	}

	rows, err := xlsxread.ReadThemeRows(cfg.XLSX)
	if err != nil {
		log.Fatalf("读取失败: %v", err)
	}
	aliasTotal := 0
	for _, r := range rows {
		aliasTotal += len(r.Aliases)
		fmt.Printf("  %-3s %-6s 上位=%s 别名=%d\n", r.ID, r.Name, parentOr(r.Parent, "根"), len(r.Aliases))
	}
	fmt.Printf("解析完成：%d 行，别名共 %d 个\n", len(rows), aliasTotal)

	store, err := neo4jstore.Connect(ctx, cfg.Neo4j.URI, cfg.Neo4j.User, cfg.Neo4j.Password, cfg.Neo4j.Database)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer store.Close(ctx)

	if err := store.EnsureConstraints(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	for _, r := range rows {
		if err := store.CreateTheme(ctx, r); err != nil {
			log.Fatalf("写入失败: %v", err)
		}
	}

	var warned int
	for _, r := range rows {
		if r.Parent == "" {
			continue
		}
		if err := store.LinkBroader(ctx, r.ID, r.Parent); err != nil {
			warned++
			fmt.Printf("警告: %v\n", err)
		}
	}

	nodes, edges, err := store.Counts(ctx)
	if err != nil {
		log.Fatalf("统计失败: %v", err)
	}
	fmt.Printf("导入完成：写入主题 %d 条, 上位缺失 %d; 库内共 Theme %d 个、BROADER %d 条\n",
		len(rows), warned, nodes, edges)
}

func parentOr(p, fallback string) string {
	if p == "" {
		return fallback
	}
	return p
}
