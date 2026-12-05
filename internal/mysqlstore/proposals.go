package mysqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/LiuAnzheng/virtue-graph/internal/proposal"
)

const caseProposalTable = "t_virtue_case_proposal"
const themeProposalTable = "t_virtue_theme_proposal"

func (s *Store) CreateCaseProposal(ctx context.Context, p *proposal.CaseProposal) error {
	res, err := s.client.ExecContext(ctx,
		`INSERT INTO t_virtue_case_proposal (content, source_doc, source_page, source_url) VALUES (?, ?, ?, ?)`,
		p.Content, p.SourceDoc, p.SourcePage, p.SourceURL)
	if err != nil {
		return fmt.Errorf("插入 %s 失败: %w", caseProposalTable, err)
	}
	p.ID, err = res.LastInsertId()
	if err != nil {
		return fmt.Errorf("获取案例提案自增 id 失败: %w", err)
	}
	return nil
}

func (s *Store) FinishExtraction(ctx context.Context, caseID int64, themes []proposal.ThemeProposal) error {
	tx, err := s.client.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	insStmt, err := tx.PrepareContext(ctx,
		`INSERT INTO t_virtue_theme_proposal
		 (case_proposal_id, mention_name, quote, kind, theme_id, parent_id, reason, recall_candidates)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("准备插入语句失败: %w", err)
	}
	defer insStmt.Close()

	for i := range themes {
		candidates, err := json.Marshal(themes[i].RecallCandidates)
		if err != nil {
			return fmt.Errorf("序列化 recall_candidates 失败: %w", err)
		}
		if _, err := insStmt.ExecContext(ctx, caseID,
			themes[i].MentionName, themes[i].Quote, themes[i].Kind,
			themes[i].ThemeID, themes[i].ParentID, themes[i].Reason, string(candidates)); err != nil {
			return fmt.Errorf("插入主题提案 %q 失败: %w", themes[i].MentionName, err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE t_virtue_case_proposal SET extract_status = 'DONE' WHERE id = ? AND extract_status = 'RUNNING'`, caseID); err != nil {
		return fmt.Errorf("更新流水线状态失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

func (s *Store) FailExtraction(ctx context.Context, caseID int64) error {
	if _, err := s.client.ExecContext(ctx,
		`UPDATE t_virtue_case_proposal SET extract_status = 'FAILED' WHERE id = ? AND extract_status = 'RUNNING'`, caseID); err != nil {
		return fmt.Errorf("更新流水线状态失败: %w", err)
	}
	return nil
}

func (s *Store) FailRunningProposals(ctx context.Context) (int64, error) {
	res, err := s.client.ExecContext(ctx,
		`UPDATE t_virtue_case_proposal SET extract_status = 'FAILED' WHERE extract_status = 'RUNNING'`)
	if err != nil {
		return 0, fmt.Errorf("清理残留流水线任务失败: %w", err)
	}
	return res.RowsAffected()
}

func (s *Store) GetCaseProposal(ctx context.Context, id int64) (*proposal.CaseProposal, error) {
	var p proposal.CaseProposal
	err := s.client.QueryRowContext(ctx,
		`SELECT id, content, source_doc, source_page, source_url, extract_status, decision, synced, reviewed_at, created_at, updated_at, is_deleted
		 FROM t_virtue_case_proposal WHERE id = ? AND is_deleted = 0`, id).
		Scan(&p.ID, &p.Content, &p.SourceDoc, &p.SourcePage, &p.SourceURL, &p.ExtractStatus, &p.Decision,
			&p.Synced, &p.ReviewedAt, &p.CreatedAt, &p.UpdatedAt, &p.IsDeleted)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", caseProposalTable, err)
	}
	return &p, nil
}

func (s *Store) ListThemeProposals(ctx context.Context, caseID int64) ([]proposal.ThemeProposal, error) {
	rows, err := s.client.QueryContext(ctx,
		`SELECT id, case_proposal_id, mention_name, quote, kind, theme_id, parent_id, reason, recall_candidates, decision, created_at, updated_at, is_deleted
		 FROM t_virtue_theme_proposal WHERE case_proposal_id = ? AND is_deleted = 0 ORDER BY id`, caseID)
	if err != nil {
		return nil, fmt.Errorf("查询 %s 失败: %w", themeProposalTable, err)
	}
	defer rows.Close()

	out := make([]proposal.ThemeProposal, 0, 8)
	for rows.Next() {
		var t proposal.ThemeProposal
		var candidates string
		if err := rows.Scan(&t.ID, &t.CaseProposalID, &t.MentionName, &t.Quote, &t.Kind, &t.ThemeID,
			&t.ParentID, &t.Reason, &candidates, &t.Decision, &t.CreatedAt, &t.UpdatedAt, &t.IsDeleted); err != nil {
			return nil, fmt.Errorf("读取 %s 行失败: %w", themeProposalTable, err)
		}
		if err := json.Unmarshal([]byte(candidates), &t.RecallCandidates); err != nil {
			return nil, fmt.Errorf("解析 recall_candidates 失败: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GraphLock(ctx context.Context) (running int64, pending int64, err error) {
	err = s.client.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(extract_status = 'RUNNING'), 0),
		        COALESCE(SUM(decision = 'PENDING' AND extract_status = 'DONE'), 0)
		 FROM t_virtue_case_proposal WHERE is_deleted = 0`).
		Scan(&running, &pending)
	if err != nil {
		return 0, 0, fmt.Errorf("查询图谱锁失败: %w", err)
	}
	return running, pending, nil
}
