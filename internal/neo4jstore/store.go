package neo4jstore

import (
	"context"
	"fmt"
	"time"

	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"github.com/neo4j/neo4j-go-driver/v5/neo4j/config"

	"github.com/LiuAnzheng/virtue-graph-build/internal/xlsxread"
)

type Store struct {
	driver neo4j.DriverWithContext
	db     string
}

func Connect(ctx context.Context, uri, user, password, database string) (*Store, error) {
	driver, err := neo4j.NewDriverWithContext(uri, neo4j.BasicAuth(user, password, ""),
		func(c *config.Config) {
			c.ConnectionAcquisitionTimeout = 10 * time.Second
		})
	if err != nil {
		return nil, fmt.Errorf("创建驱动失败: %w", err)
	}
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		return nil, fmt.Errorf("连接 Neo4j 失败（%s,用户 %s): %w", uri, user, err)
	}
	return &Store{driver: driver, db: database}, nil
}

func (s *Store) Close(ctx context.Context) error {
	return s.driver.Close(ctx)
}

func (s *Store) EnsureConstraints(ctx context.Context) error {
	_, err := s.exec(ctx,
		`CREATE CONSTRAINT theme_id IF NOT EXISTS FOR (t:Theme) REQUIRE t.id IS UNIQUE`, nil)
	if err != nil {
		return fmt.Errorf("建约束失败: %w", err)
	}
	_, err = s.exec(ctx,
		`CREATE INDEX theme_prefLabel IF NOT EXISTS FOR (t:Theme) ON (t.prefLabel)`, nil)
	if err != nil {
		return fmt.Errorf("建索引失败: %w", err)
	}
	return nil
}

func (s *Store) CreateTheme(ctx context.Context, r xlsxread.ThemeRow) error {
	_, err := s.exec(ctx, `
		CREATE (t:Theme {
			id:          $id,
			prefLabel:   $name,
			altLabels:   $aliases,
			sourceDoc:   $sourceDoc,
			sourceQuote: $sourceQuote
		})`,
		map[string]any{
			"id":          r.ID,
			"name":        r.Name,
			"aliases":     r.Aliases,
			"sourceDoc":   r.SourceDoc,
			"sourceQuote": r.SourceQuote,
		})
	if err != nil {
		return fmt.Errorf("创建 %s(%s) 失败: %w", r.Name, r.ID, err)
	}
	return nil
}

func (s *Store) LinkBroader(ctx context.Context, childID, parentLabel string) error {
	summary, err := s.exec(ctx, `
		MATCH (c:Theme {id: $id})
		MATCH (p:Theme {prefLabel: $parent})
		CREATE (c)-[:BROADER]->(p)`,
		map[string]any{"id": childID, "parent": parentLabel})
	if err != nil {
		return fmt.Errorf("连边 %s→%s 失败: %w", childID, parentLabel, err)
	}
	if summary.Counters().RelationshipsCreated() == 0 {
		return fmt.Errorf("上位主题 %q 不存在（子节点 %s)", parentLabel, childID)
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
	session := s.driver.NewSession(ctx, neo4j.SessionConfig{DatabaseName: s.db})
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
	session := s.driver.NewSession(ctx, neo4j.SessionConfig{DatabaseName: s.db})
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
