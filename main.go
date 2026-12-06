package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/LiuAnzheng/virtue-graph/internal/config"
	"github.com/LiuAnzheng/virtue-graph/internal/embedding"
	"github.com/LiuAnzheng/virtue-graph/internal/llm"
	"github.com/LiuAnzheng/virtue-graph/internal/mysqlstore"
	"github.com/LiuAnzheng/virtue-graph/internal/neo4jstore"
	"github.com/LiuAnzheng/virtue-graph/internal/qdrantstore"
	"github.com/LiuAnzheng/virtue-graph/internal/serve/api"
	"github.com/LiuAnzheng/virtue-graph/internal/serve/backend"
	"github.com/LiuAnzheng/virtue-graph/internal/serve/backend/proposalpipeline"
	"github.com/LiuAnzheng/virtue-graph/internal/xlsxread"
)

const configPath = "config.yaml"

func main() {
	if len(os.Args) != 2 {
		usage()
	}
	switch os.Args[1] {
	case "first-build":
		firstBuild()
	case "serve":
		serve()
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `用法: %s <子命令>

子命令:
  first-build   初始化图谱骨架：读取主题词表 xlsx,写入 MySQL、Neo4j、Qdrant。
                只应在首次构建时执行一次，重复执行会写入重复数据
  serve         启动后端服务与 Recall API

配置从当前目录的 config.yaml 读取(模板见 config_example.yaml), 请在仓库根目录下运行
`, filepath.Base(os.Args[0]))
	os.Exit(2)
}

// 启动后端服务与Recall API
func serve() {
	ctx := context.Background()

	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("%v", err)
	}

	mysqlStore, err := mysqlstore.Connect(ctx, cfg.MySQL)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer mysqlStore.Close()
	if n, err := mysqlStore.FailRunningProposals(ctx); err != nil {
		log.Fatalf("%v", err)
	} else if n > 0 {
		log.Printf("已把 %d 条残留 RUNNING 提案置为 FAILED", n)
	}
	if n, err := mysqlStore.RejectPendingProposals(ctx); err != nil {
		log.Fatalf("%v", err)
	} else if n > 0 {
		log.Printf("已把 %d 条待审批提案置为 REJECTED", n)
	}

	qdrantStore, err := qdrantstore.Connect(ctx, cfg.Qdrant)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer qdrantStore.Close()
	if err := qdrantStore.CheckCollection(ctx); err != nil {
		log.Fatalf("%v", err)
	}

	neo4jStore, err := neo4jstore.Connect(ctx, cfg.Neo4j)
	if err != nil {
		log.Fatalf("%v", err)
	}
	defer neo4jStore.Close(ctx)

	embedClient, err := embedding.New(cfg.Embedding)
	if err != nil {
		log.Fatalf("%v", err)
	}
	llmClient, err := llm.New(cfg.LLM)
	if err != nil {
		log.Fatalf("%v", err)
	}
	pipeline := proposalpipeline.New(llmClient, embedClient, mysqlStore, qdrantStore)

	mux := http.NewServeMux()
	backend.Register(mux, mysqlStore, neo4jStore, pipeline, backend.NewGraphLock())
	api.Register(mux)

	addr := fmt.Sprintf(":%d", cfg.Server.Port)
	endpoints := append(backend.Endpoints(), api.Endpoints()...)
	log.Printf("监听 %s\n可用端点:\n  %s", addr, strings.Join(endpoints, "\n  "))
	log.Fatal(http.ListenAndServe(addr, mux))
}

// firstBuild 仅仅初始化图谱骨架时需要执行
func firstBuild() {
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
