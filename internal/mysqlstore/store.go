package mysqlstore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	_ "github.com/go-sql-driver/mysql"

	"github.com/LiuAnzheng/virtue-graph/internal/config"
	"github.com/LiuAnzheng/virtue-graph/internal/theme"
	"github.com/LiuAnzheng/virtue-graph/internal/xlsxread"
)

const themeTable = "t_virtue_theme"

type Store struct {
	client   *sql.DB
	database string
}

func Connect(ctx context.Context, cfg config.MySQLConfig) (*Store, error) {
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=true&loc=Local",
		cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.Database)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开 MySQL 失败: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接 MySQL 失败（%s:%d/%s, 用户 %s): %w", cfg.Host, cfg.Port, cfg.Database, cfg.User, err)
	}
	return &Store{client: db, database: cfg.Database}, nil
}

func (s *Store) Close() error { return s.client.Close() }

func (s *Store) ListThemes(ctx context.Context) ([]theme.Theme, error) {
	rows, err := s.client.QueryContext(ctx,
		`SELECT id, name, aliases, parent_id, source_doc, source_quote, created_at, updated_at, is_deleted
		 FROM t_virtue_theme WHERE is_deleted = 0 ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("查询 %s 失败: %w", themeTable, err)
	}
	defer rows.Close()

	themes := make([]theme.Theme, 0, 32)
	for rows.Next() {
		var t theme.Theme
		var aliases string
		if err := rows.Scan(&t.ID, &t.Name, &aliases, &t.ParentID, &t.SourceDoc, &t.SourceQuote,
			&t.CreatedAt, &t.UpdatedAt, &t.IsDeleted); err != nil {
			return nil, fmt.Errorf("读取 %s 行失败: %w", themeTable, err)
		}
		for _, a := range strings.Split(aliases, "/") {
			if a = strings.TrimSpace(a); a != "" {
				t.Aliases = append(t.Aliases, a)
			}
		}
		themes = append(themes, t)
	}
	return themes, rows.Err()
}

func (s *Store) CheckSchema(ctx context.Context) error {
	var n int
	if err := s.client.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?`,
		s.database).Scan(&n); err != nil {
		return fmt.Errorf("查询数据库列表失败: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("MySQL 数据库 %q 不存在", s.database)
	}
	if err := s.client.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`,
		s.database, themeTable).Scan(&n); err != nil {
		return fmt.Errorf("查询表列表失败: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("MySQL 表 %s.%s 不存在", s.database, themeTable)
	}
	return nil
}

func (s *Store) ImportThemes(ctx context.Context, rows []xlsxread.ThemeRow) ([]theme.Theme, error) {
	tx, err := s.client.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	insStmt, err := tx.PrepareContext(ctx,
		`INSERT INTO t_virtue_theme (name, aliases, parent_id, source_doc, source_quote)
		 VALUES (?, ?, 0, ?, ?)`)
	if err != nil {
		return nil, fmt.Errorf("准备插入语句失败: %w", err)
	}
	defer insStmt.Close()

	themes := make([]theme.Theme, 0, len(rows))
	nameToID := make(map[string]int64, len(rows))
	for _, r := range rows {
		res, err := insStmt.ExecContext(ctx,
			r.Name, strings.Join(r.Aliases, "/"), r.SourceDoc, r.SourceQuote)
		if err != nil {
			return nil, fmt.Errorf("插入 %q 失败: %w", r.Name, err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return nil, fmt.Errorf("获取 %q 自增 id 失败: %w", r.Name, err)
		}
		nameToID[r.Name] = id
		themes = append(themes, theme.Theme{
			ID:          id,
			Name:        r.Name,
			Aliases:     r.Aliases,
			SourceDoc:   r.SourceDoc,
			SourceQuote: r.SourceQuote,
		})
	}

	updStmt, err := tx.PrepareContext(ctx,
		`UPDATE t_virtue_theme SET parent_id = ? WHERE id = ?`)
	if err != nil {
		return nil, fmt.Errorf("准备更新语句失败: %w", err)
	}
	defer updStmt.Close()

	for i := range themes {
		if rows[i].ParentName == "" {
			continue
		}
		themes[i].ParentID = nameToID[rows[i].ParentName]
		if _, err := updStmt.ExecContext(ctx, themes[i].ParentID, themes[i].ID); err != nil {
			return nil, fmt.Errorf("回填 %q 的 parent_id 失败: %w", themes[i].Name, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("提交事务失败: %w", err)
	}
	return themes, nil
}
