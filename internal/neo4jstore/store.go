package neo4jstore

import (
	"context"
	"fmt"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	neo4jconfig "github.com/neo4j/neo4j-go-driver/v5/neo4j/config"

	"github.com/LiuAnzheng/virtue-graph/internal/config"
	"github.com/LiuAnzheng/virtue-graph/internal/theme"
)

type Store struct {
	client   neo4j.DriverWithContext
	database string
}

func Connect(ctx context.Context, cfg config.Neo4jConfig) (*Store, error) {
	client, err := neo4j.NewDriverWithContext(cfg.URI, neo4j.BasicAuth(cfg.User, cfg.Password, ""),
		func(c *neo4jconfig.Config) {
			c.ConnectionAcquisitionTimeout = 10 * time.Second
		})
	if err != nil {
		return nil, fmt.Errorf("创建驱动失败: %w", err)
	}
	if err := client.VerifyConnectivity(ctx); err != nil {
		_ = client.Close(ctx)
		return nil, fmt.Errorf("连接 Neo4j 失败（%s,用户 %s): %w", cfg.URI, cfg.User, err)
	}
	return &Store{client: client, database: cfg.Database}, nil
}

func (s *Store) Close(ctx context.Context) error {
	return s.client.Close(ctx)
}

func (s *Store) CheckDatabase(ctx context.Context) error {
	session := s.client.NewSession(ctx, neo4j.SessionConfig{DatabaseName: "system"})
	defer session.Close(ctx)
	found := false
	_, err := session.ExecuteRead(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		res, err := tx.Run(ctx, "SHOW DATABASES", nil)
		if err != nil {
			return nil, err
		}
		recs, err := res.Collect(ctx)
		if err != nil {
			return nil, err
		}
		for _, rec := range recs {
			if v, ok := rec.Get("name"); ok && v.(string) == s.database {
				found = true
				return nil, nil
			}
		}
		return nil, nil
	})
	if err != nil {
		return fmt.Errorf("查询 Neo4j 数据库列表失败: %w", err)
	}
	if !found {
		return fmt.Errorf("Neo4j 数据库 %q 不存在", s.database)
	}
	return nil
}

func (s *Store) EnsureConstraints(ctx context.Context) error {
	_, err := s.exec(ctx,
		`CREATE CONSTRAINT theme_id IF NOT EXISTS FOR (t:Theme) REQUIRE t.id IS UNIQUE`, nil)
	if err != nil {
		return fmt.Errorf("建约束失败: %w", err)
	}
	_, err = s.exec(ctx,
		`CREATE INDEX theme_name IF NOT EXISTS FOR (t:Theme) ON (t.name)`, nil)
	if err != nil {
		return fmt.Errorf("建索引失败: %w", err)
	}
	return nil
}

func (s *Store) CreateTheme(ctx context.Context, t theme.Theme) error {
	_, err := s.exec(ctx, `
		CREATE (t:Theme {
			id:      $id,
			name:    $name,
			aliases: $aliases
		})`,
		map[string]any{
			"id":      t.ID,
			"name":    t.Name,
			"aliases": t.Aliases,
		})
	if err != nil {
		return fmt.Errorf("创建 %s(id=%d) 失败: %w", t.Name, t.ID, err)
	}
	return nil
}

func (s *Store) LinkBroader(ctx context.Context, t theme.Theme) error {
	_, err := s.exec(ctx, `
		MATCH (c:Theme {id: $id})
		MATCH (p:Theme {id: $parent_id})
		CREATE (c)-[:BROADER]->(p)`,
		map[string]any{"id": t.ID, "parent_id": t.ParentID})
	if err != nil {
		return fmt.Errorf("连边 %d→%d 失败: %w", t.ID, t.ParentID, err)
	}
	return nil
}

func (s *Store) Counts(ctx context.Context) (nodes, edges int64, err error) {
	if nodes, err = s.count(ctx, `MATCH (t:Theme) RETURN count(t) AS n`); err != nil {
		return 0, 0, err
	}
	if edges, err = s.count(ctx, `MATCH ()-[r:BROADER]->() RETURN count(r) AS n`); err != nil {
		return 0, 0, err
	}
	return nodes, edges, nil
}

func (s *Store) FullGraph(ctx context.Context) (theme.Graph, error) {
	recs, err := s.query(ctx, `
		MATCH (t:Theme)
		OPTIONAL MATCH (t)-[:BROADER]->(p:Theme)
		RETURN t.id AS id, t.name AS name, t.aliases AS aliases, p.id AS parent
		ORDER BY id, parent`, nil)
	if err != nil {
		return theme.Graph{}, fmt.Errorf("查询全量图谱失败: %w", err)
	}
	return graphFromRecords(recs)
}

func graphFromRecords(recs []*neo4j.Record) (theme.Graph, error) {
	g := theme.Graph{
		Nodes: make([]theme.Node, 0, len(recs)),
		Edges: make([]theme.Edge, 0, len(recs)),
	}
	seen := make(map[int64]bool, len(recs))
	for _, rec := range recs {
		id, ok := intField(rec, "id")
		if !ok {
			return theme.Graph{}, fmt.Errorf("主题节点的 id 不是整数")
		}
		if !seen[id] {
			seen[id] = true
			g.Nodes = append(g.Nodes, theme.Node{
				ID:      id,
				Name:    stringField(rec, "name"),
				Aliases: stringList(rec, "aliases"),
			})
		}
		if parent, ok := intField(rec, "parent"); ok {
			g.Edges = append(g.Edges, theme.Edge{SourceID: id, TargetID: parent})
		}
	}
	return g, nil
}

func (s *Store) exec(ctx context.Context, cypher string, params map[string]any) (neo4j.ResultSummary, error) {
	session := s.client.NewSession(ctx, neo4j.SessionConfig{DatabaseName: s.database})
	defer session.Close(ctx)
	var summary neo4j.ResultSummary
	_, err := session.ExecuteWrite(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		res, err := tx.Run(ctx, cypher, params)
		if err != nil {
			return nil, err
		}
		summary, err = res.Consume(ctx)
		return nil, err
	})
	return summary, err
}

func (s *Store) count(ctx context.Context, cypher string) (int64, error) {
	v, err := s.querySingle(ctx, cypher, nil)
	if err != nil {
		return 0, err
	}
	return v.(int64), nil
}

func (s *Store) querySingle(ctx context.Context, cypher string, params map[string]any) (any, error) {
	session := s.client.NewSession(ctx, neo4j.SessionConfig{DatabaseName: s.database})
	defer session.Close(ctx)
	res, err := session.ExecuteRead(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		r, err := tx.Run(ctx, cypher, params)
		if err != nil {
			return nil, err
		}
		rec, err := r.Single(ctx)
		if err != nil {
			return nil, err
		}
		return rec.Values[0], nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Store) query(ctx context.Context, cypher string, params map[string]any) ([]*neo4j.Record, error) {
	session := s.client.NewSession(ctx, neo4j.SessionConfig{DatabaseName: s.database})
	defer session.Close(ctx)
	res, err := session.ExecuteRead(ctx, func(tx neo4j.ManagedTransaction) (any, error) {
		r, err := tx.Run(ctx, cypher, params)
		if err != nil {
			return nil, err
		}
		return r.Collect(ctx)
	})
	if err != nil {
		return nil, err
	}
	return res.([]*neo4j.Record), nil
}

func intField(rec *neo4j.Record, key string) (int64, bool) {
	v, ok := rec.Get(key)
	n, isInt := v.(int64)
	return n, ok && isInt
}

func stringField(rec *neo4j.Record, key string) string {
	v, _ := rec.Get(key)
	s, _ := v.(string)
	return s
}

func stringList(rec *neo4j.Record, key string) []string {
	v, _ := rec.Get(key)
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
