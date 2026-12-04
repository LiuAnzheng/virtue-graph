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
		fmt.Printf("  %-3s %-6s 上位=%s 别名=%d\n", r.ID, r.Name, parentOr(r.Parent, "根"), len(r.Aliases))
	}
	fmt.Printf("解析完成：%d 行，别名共 %d 个\n", len(rows), aliasTotal)

	ms, err := mysqlstore.Connect(ctx, cfg.Mysql.Host, cfg.Mysql.Port, cfg.Mysql.User, cfg.Mysql.Password, cfg.Mysql.Database)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer ms.Close()
	if err := ms.CheckSchema(ctx, cfg.Mysql.Database); err != nil {
		log.Fatalf("%v", err)
	}

	nameToID, err := ms.ImportThemes(ctx, rows)
	if err != nil {
		log.Fatalf("MySQL 导入失败: %v", err)
	}
	fmt.Printf("MySQL 导入完成: t_virtue_theme 写入 %d 行\n", len(rows))

	store, err := neo4jstore.Connect(ctx, cfg.Neo4j.URI, cfg.Neo4j.User, cfg.Neo4j.Password, cfg.Neo4j.Database)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer store.Close(ctx)
	if err := store.CheckDatabase(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	if err := store.EnsureConstraints(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	for _, r := range rows {
		if err := store.CreateTheme(ctx, nameToID[r.Name], r); err != nil {
			log.Fatalf("写入失败: %v", err)
		}
	}

	var warned int
	for _, r := range rows {
		if r.Parent == "" {
			continue
		}
		if err := store.LinkBroader(ctx, nameToID[r.Name], nameToID[r.Parent]); err != nil {
			warned++
			fmt.Printf("警告: %v\n", err)
		}
	}

	nodes, edges, err := store.Counts(ctx)
	if err != nil {
		log.Fatalf("统计失败: %v", err)
	}
	fmt.Printf("Neo4j 导入完成：写入主题 %d 条, 上位缺失 %d; 库内共 Theme %d 个、BROADER %d 条\n",
		len(rows), warned, nodes, edges)

	ec, err := embedding.New(cfg.Embedding)
	if err != nil {
		log.Fatalf("%v", err)
	}

	type vecMeta struct {
		themeID int64
		isName  bool
		seq     int
	}
	var texts []string
	metas := make([]vecMeta, 0, len(rows)*5)
	for _, r := range rows {
		id := nameToID[r.Name]
		texts = append(texts, r.Name)
		metas = append(metas, vecMeta{id, true, 0})
		for ai, a := range r.Aliases {
			texts = append(texts, a)
			metas = append(metas, vecMeta{id, false, ai + 1})
		}
	}
	vecs, err := ec.Embed(ctx, texts)
	if err != nil {
		log.Fatalf("%v", err)
	}

	qs, err := qdrantstore.Connect(ctx, cfg.Qdrant.Host, cfg.Qdrant.Port)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer qs.Close()

	if err := qs.CheckCollection(ctx, cfg.Qdrant.Collection); err != nil {
		log.Fatalf("%v", err)
	}

	pts := make([]qdrantstore.Point, len(vecs))
	for i, v := range vecs {
		m := metas[i]
		pts[i] = qdrantstore.Point{
			Num:     uint64(m.themeID*1000 + int64(m.seq)),
			ThemeID: m.themeID,
			Text:    texts[i],
			IsName:  m.isName,
			Vector:  v,
		}
	}
	if err := qs.UpsertPoints(ctx, cfg.Qdrant.Collection, pts); err != nil {
		log.Fatalf("%v", err)
	}

	count, err := qs.Count(ctx, cfg.Qdrant.Collection)
	if err != nil {
		log.Fatalf("%v", err)
	}
	fmt.Printf("Qdrant 导入完成: collection %s 共 %d 个向量点(期望 %d), 模型 %s, 维度 %d\n",
		cfg.Qdrant.Collection, count, len(pts), ec.Model(), len(vecs[0]))
}

func parentOr(p, fallback string) string {
	if p == "" {
		return fallback
	}
	return p
}
