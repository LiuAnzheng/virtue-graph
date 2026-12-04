package main

import (
	"context"
	"fmt"
	"log"

	"github.com/LiuAnzheng/virtue-graph-build/internal/config"
	"github.com/LiuAnzheng/virtue-graph-build/internal/embedding"
	"github.com/LiuAnzheng/virtue-graph-build/internal/mysqlstore"
	"github.com/LiuAnzheng/virtue-graph-build/internal/neo4jstore"
	"github.com/LiuAnzheng/virtue-graph-build/internal/qdrantstore"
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
		fmt.Printf("  %-3s %-6s 上位=%s 别名=%d\n", r.Seq, r.Name, parentOr(r.ParentName, "根"), len(r.Aliases))
	}
	fmt.Printf("解析完成：%d 行，别名共 %d 个\n", len(rows), aliasTotal)

	mysqlStore, err := mysqlstore.Connect(ctx, cfg.MySQL)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer mysqlStore.Close()
	if err := mysqlStore.CheckSchema(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	themes, err := mysqlStore.ImportThemes(ctx, rows)
	if err != nil {
		log.Fatalf("MySQL 导入失败: %v", err)
	}
	fmt.Printf("MySQL 导入完成: t_virtue_theme 写入 %d 行\n", len(themes))

	neo4jStore, err := neo4jstore.Connect(ctx, cfg.Neo4j)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer neo4jStore.Close(ctx)
	if err := neo4jStore.CheckDatabase(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	if err := neo4jStore.EnsureConstraints(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	for _, t := range themes {
		if err := neo4jStore.CreateTheme(ctx, t); err != nil {
			log.Fatalf("写入失败: %v", err)
		}
	}

	var warned int
	for i, t := range themes {
		if rows[i].ParentName == "" {
			continue
		}
		if err := neo4jStore.LinkBroader(ctx, t); err != nil {
			warned++
			fmt.Printf("警告: %v\n", err)
		}
	}

	nodes, edges, err := neo4jStore.Counts(ctx)
	if err != nil {
		log.Fatalf("统计失败: %v", err)
	}
	fmt.Printf("Neo4j 导入完成：写入主题 %d 条, 上位缺失 %d; 库内共 Theme %d 个、BROADER %d 条\n",
		len(themes), warned, nodes, edges)

	embedClient, err := embedding.New(cfg.Embedding)
	if err != nil {
		log.Fatalf("%v", err)
	}

	pts := qdrantstore.BuildPoints(themes)
	texts := make([]string, len(pts))
	for i, p := range pts {
		texts[i] = p.Text
	}
	vecs, err := embedClient.Embed(ctx, texts)
	if err != nil {
		log.Fatalf("%v", err)
	}
	for i := range pts {
		pts[i].Vector = vecs[i]
	}

	qdrantStore, err := qdrantstore.Connect(ctx, cfg.Qdrant)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer qdrantStore.Close()

	if err := qdrantStore.CheckCollection(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	if err := qdrantStore.UpsertPoints(ctx, pts); err != nil {
		log.Fatalf("%v", err)
	}

	count, err := qdrantStore.Count(ctx)
	if err != nil {
		log.Fatalf("%v", err)
	}
	fmt.Printf("Qdrant 导入完成: collection %s 共 %d 个向量点(期望 %d), 模型 %s, 维度 %d\n",
		cfg.Qdrant.Collection, count, len(pts), embedClient.Model(), len(vecs[0]))
}

func parentOr(p, fallback string) string {
	if p == "" {
		return fallback
	}
	return p
}
