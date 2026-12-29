package backend

import (
	"context"
	"log"
	"time"

	"github.com/LiuAnzheng/virtue-graph/internal/mysqlstore"
)

const extractionTimeout = 10 * time.Minute

func RecoverExtractions(ctx context.Context, store *mysqlstore.Store) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		cleanup, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		n, err := store.FailExpiredExtractions(cleanup, extractionTimeout+time.Minute)
		cancel()
		if err != nil {
			log.Printf("清理超时抽取任务失败: %v", err)
		} else if n > 0 {
			log.Printf("已将 %d 条超时抽取任务标为 FAILED", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
