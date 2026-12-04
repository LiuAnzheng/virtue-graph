package neo4jstore

import (
	"context"
	"fmt"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	neo4jconfig "github.com/neo4j/neo4j-go-driver/v5/neo4j/config"

	"github.com/LiuAnzheng/virtue-graph-build/internal/config"
	"github.com/LiuAnzheng/virtue-graph-build/internal/theme"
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
