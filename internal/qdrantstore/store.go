package qdrantstore

import (
	"context"
	"fmt"

	"github.com/qdrant/go-client/qdrant"

	"github.com/LiuAnzheng/virtue-graph/internal/config"
	"github.com/LiuAnzheng/virtue-graph/internal/theme"
)

type Store struct {
	client     *qdrant.Client
	collection string
}

func Connect(ctx context.Context, cfg config.QdrantConfig) (*Store, error) {
	c, err := qdrant.NewClient(&qdrant.Config{Host: cfg.Host, Port: cfg.Port})
	if err != nil {
		return nil, fmt.Errorf("连接 Qdrant 失败(%s:%d): %w", cfg.Host, cfg.Port, err)
	}
	return &Store{client: c, collection: cfg.Collection}, nil
}

func (s *Store) Close() error { return s.client.Close() }

func (s *Store) CheckCollection(ctx context.Context) error {
	exists, err := s.client.CollectionExists(ctx, s.collection)
	if err != nil {
		return fmt.Errorf("检查集合 %s 失败: %w", s.collection, err)
	}
	if !exists {
		return fmt.Errorf("Qdrant 集合 %q 不存在", s.collection)
	}
	return nil
}

type Point struct {
	PointID uint64 // Qdrant 点 id = id*1000 + 序号(0=规范名，别名从 1 起)
	ID      int64
	Text    string
	IsName  bool
	Vector  []float32
}

func BuildPoints(themes []theme.Theme) []Point {
	pts := make([]Point, 0, len(themes)*2)
	for _, t := range themes {
		pts = append(pts, Point{PointID: uint64(t.ID * 1000), ID: t.ID, Text: t.Name, IsName: true})
		for i, a := range t.Aliases {
			pts = append(pts, Point{PointID: uint64(t.ID*1000 + int64(i+1)), ID: t.ID, Text: a})
		}
	}
	return pts
}

func (s *Store) UpsertPoints(ctx context.Context, pts []Point) error {
	if len(pts) == 0 {
		return nil
	}
	points := make([]*qdrant.PointStruct, 0, len(pts))
	for _, p := range pts {
		points = append(points, &qdrant.PointStruct{
			Id:      qdrant.NewIDNum(p.PointID),
			Vectors: qdrant.NewVectors(p.Vector...),
			Payload: qdrant.NewValueMap(map[string]any{
				"id":      p.ID,
				"text":    p.Text,
				"is_name": p.IsName,
			}),
		})
	}
	if _, err := s.client.Upsert(ctx, &qdrant.UpsertPoints{
		CollectionName: s.collection,
		Points:         points,
	}); err != nil {
		return fmt.Errorf("写入 %d 个向量点失败: %w", len(pts), err)
	}
	return nil
}

func (s *Store) Count(ctx context.Context) (uint64, error) {
	return s.client.Count(ctx, &qdrant.CountPoints{
		CollectionName: s.collection,
		Exact:          qdrant.PtrOf(true),
	})
}

func (s *Store) SearchNearest(ctx context.Context, vector []float32, limit int) ([]Point, error) {
	pts, err := s.client.Query(ctx, &qdrant.QueryPoints{
		CollectionName: s.collection,
		Query:          qdrant.NewQueryDense(vector),
		Limit:          qdrant.PtrOf(uint64(limit)),
		WithPayload:    qdrant.NewWithPayload(true),
	})
	if err != nil {
		return nil, fmt.Errorf("查询 Qdrant 失败: %w", err)
	}
	out := make([]Point, 0, len(pts))
	for _, sp := range pts {
		payload := sp.GetPayload()
		out = append(out, Point{
			PointID: sp.GetId().GetNum(),
			ID:      payload["id"].GetIntegerValue(),
			Text:    payload["text"].GetStringValue(),
			IsName:  payload["is_name"].GetBoolValue(),
		})
	}
	return out, nil
}
