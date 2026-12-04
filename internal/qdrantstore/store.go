package qdrantstore

import (
	"context"
	"fmt"

	"github.com/qdrant/go-client/qdrant"
)

type Store struct {
	client *qdrant.Client
}

func Connect(ctx context.Context, host string, port int) (*Store, error) {
	c, err := qdrant.NewClient(&qdrant.Config{Host: host, Port: port})
	if err != nil {
		return nil, fmt.Errorf("连接 Qdrant 失败(%s:%d): %w", host, port, err)
	}
	return &Store{client: c}, nil
}

func (s *Store) Close() error { return s.client.Close() }

func (s *Store) CheckCollection(ctx context.Context, name string) error {
	exists, err := s.client.CollectionExists(ctx, name)
	if err != nil {
		return fmt.Errorf("检查集合 %s 失败: %w", name, err)
	}
	if !exists {
		return fmt.Errorf("Qdrant 集合 %q 不存在", name)
	}
	return nil
}

type Point struct {
	Num     uint64
	ThemeID int64
	Text    string
	IsName  bool
	Vector  []float32
}

func (s *Store) UpsertPoints(ctx context.Context, collection string, pts []Point) error {
	if len(pts) == 0 {
		return nil
	}
	points := make([]*qdrant.PointStruct, 0, len(pts))
	for _, p := range pts {
		points = append(points, &qdrant.PointStruct{
			Id:      qdrant.NewIDNum(p.Num),
			Vectors: qdrant.NewVectors(p.Vector...),
			Payload: qdrant.NewValueMap(map[string]any{
				"id":      p.ThemeID,
				"text":    p.Text,
				"is_name": p.IsName,
			}),
		})
	}
	if _, err := s.client.Upsert(ctx, &qdrant.UpsertPoints{
		CollectionName: collection,
		Points:         points,
	}); err != nil {
		return fmt.Errorf("写入 %d 个向量点失败: %w", len(pts), err)
	}
	return nil
}

func (s *Store) Count(ctx context.Context, collection string) (uint64, error) {
	return s.client.Count(ctx, &qdrant.CountPoints{
		CollectionName: collection,
		Exact:          qdrant.PtrOf(true),
	})
}
