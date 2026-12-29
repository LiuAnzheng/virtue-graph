package mysqlstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/LiuAnzheng/virtue-graph/internal/proposal"
)

const caseProposalTable = "t_virtue_case_proposal"
const themeProposalTable = "t_virtue_theme_proposal"

const caseProposalColumns = `id, content, source_doc, source_page, source_url,
extract_status, decision, synced, UNIX_TIMESTAMP(reviewed_at), created_at, updated_at, is_deleted`

var (
	ErrGraphLocked      = errors.New("图谱已锁定，正在提交、抽取或等待审批")
	ErrDuplicateContent = errors.New("已有相同的案例原文，请勿重复提交")
	ErrDuplicateSource  = errors.New("已有案例使用相同出处，请确认本次录入的是另一段原文")
	ErrProposalNotFound = errors.New("提案不存在")
	ErrNotPending       = errors.New("仅可审批已抽取完成且仍待审批的提案")
)

func (s *Store) CreateCaseProposal(ctx context.Context, p *proposal.CaseProposal, confirmSource bool) error {
	if err := p.ValidateSource(); err != nil {
		return err
	}
	conn, err := s.client.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	name := "virtue:proposals:" + s.database
	var acquired int
	if err := conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 0)`, name).Scan(&acquired); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return fmt.Errorf("获取提交锁失败: %w", err)
	}
	if acquired != 1 {
		return ErrGraphLocked
	}
	defer releaseSubmitLock(conn, name)

	running, pending, err := scanGraphLock(conn.QueryRowContext(ctx, graphLockSQL))
	if err != nil {
		return err
	}
	if running != 0 || pending != 0 {
		return ErrGraphLocked
	}
	if err := checkDuplicates(ctx, conn, p, confirmSource); err != nil {
		return err
	}
	res, err := conn.ExecContext(ctx,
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

func releaseSubmitLock(conn *sql.Conn, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var released int
	if err := conn.QueryRowContext(ctx, `SELECT RELEASE_LOCK(?)`, name).Scan(&released); err != nil || released != 1 {
		log.Printf("释放提交锁失败，丢弃连接: %v", err)
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}

func checkDuplicates(ctx context.Context, conn *sql.Conn, p *proposal.CaseProposal, confirmSource bool) error {
	rows, err := conn.QueryContext(ctx, `SELECT content, source_doc, source_page, source_url
		FROM t_virtue_case_proposal WHERE is_deleted = 0 AND extract_status = 'DONE' AND decision = 'APPROVED'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	content := proposal.CompactSpaces(p.Content)
	shared := false
	for rows.Next() {
		var other proposal.CaseProposal
		if err := rows.Scan(&other.Content, &other.SourceDoc, &other.SourcePage, &other.SourceURL); err != nil {
			return err
		}
		if proposal.CompactSpaces(other.Content) == content {
			return ErrDuplicateContent
		}
		if !confirmSource && !shared && p.SharesSource(&other) {
			shared = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if shared {
		return ErrDuplicateSource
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

	res, err := tx.ExecContext(ctx,
		`UPDATE t_virtue_case_proposal SET extract_status = 'DONE' WHERE id = ? AND is_deleted = 0 AND extract_status = 'RUNNING'`, caseID)
	if err != nil {
		return fmt.Errorf("更新流水线状态失败: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("读取流水线状态更新条数失败: %w", err)
	} else if n == 0 {
		return fmt.Errorf("案例提案 %d 已不在抽取中（可能被重启清理置为 FAILED），丢弃 %d 条主题提案", caseID, len(themes))
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务失败: %w", err)
	}
	return nil
}

func (s *Store) FailExtraction(ctx context.Context, caseID int64) error {
	if _, err := s.client.ExecContext(ctx,
		`UPDATE t_virtue_case_proposal SET extract_status = 'FAILED' WHERE id = ? AND is_deleted = 0 AND extract_status = 'RUNNING'`, caseID); err != nil {
		return fmt.Errorf("更新流水线状态失败: %w", err)
	}
	return nil
}

func (s *Store) FailExpiredExtractions(ctx context.Context, maxAge time.Duration) (int64, error) {
	res, err := s.client.ExecContext(ctx, `UPDATE t_virtue_case_proposal SET extract_status = 'FAILED'
		WHERE is_deleted = 0 AND extract_status = 'RUNNING' AND created_at < NOW() - INTERVAL ? SECOND`, int64(maxAge/time.Second))
	if err != nil {
		return 0, fmt.Errorf("清理超时抽取任务失败: %w", err)
	}
	return res.RowsAffected()
}

func (s *Store) ReviewCaseProposal(ctx context.Context, id int64, decision string) error {
	if decision != "APPROVED" && decision != "REJECTED" {
		return fmt.Errorf("不支持的审批决定: %s", decision)
	}
	tx, err := s.client.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := scanCaseProposal(tx.QueryRowContext(ctx,
		`SELECT `+caseProposalColumns+` FROM t_virtue_case_proposal WHERE id = ? AND is_deleted = 0 FOR UPDATE`, id))
	if err != nil {
		return err
	}
	if p == nil {
		return ErrProposalNotFound
	}
	if p.ExtractStatus != "DONE" || p.Decision != "PENDING" {
		return ErrNotPending
	}
	if decision == "APPROVED" {
		if err := p.ValidateSource(); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE t_virtue_theme_proposal SET decision = ?
		WHERE case_proposal_id = ? AND is_deleted = 0 AND decision = 'PENDING'`, decision, id); err != nil {
		return fmt.Errorf("更新主题提案审批决定失败: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE t_virtue_case_proposal SET decision = ?, reviewed_at = NOW()
		WHERE id = ?`, decision, id); err != nil {
		return fmt.Errorf("更新案例提案审批决定失败: %w", err)
	}
	return tx.Commit()
}

func (s *Store) GetCaseProposal(ctx context.Context, id int64) (*proposal.CaseProposal, error) {
	return scanCaseProposal(s.client.QueryRowContext(ctx,
		`SELECT `+caseProposalColumns+` FROM t_virtue_case_proposal WHERE id = ? AND is_deleted = 0`, id))
}

func scanCaseProposal(row interface{ Scan(dest ...any) error }) (*proposal.CaseProposal, error) {
	var p proposal.CaseProposal
	var reviewed sql.NullInt64
	err := row.Scan(&p.ID, &p.Content, &p.SourceDoc, &p.SourcePage, &p.SourceURL, &p.ExtractStatus, &p.Decision,
		&p.Synced, &reviewed, &p.CreatedAt, &p.UpdatedAt, &p.IsDeleted)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", caseProposalTable, err)
	}
	if reviewed.Valid {
		at := time.Unix(reviewed.Int64, 0)
		p.ReviewedAt = &at
	}
	return &p, nil
}

type CaseProposalFilter struct {
	ExtractStatus string
	Decision      string
	Limit         int
	Offset        int
}

func (s *Store) ListCaseProposals(ctx context.Context, f CaseProposalFilter) ([]proposal.CaseProposal, int64, error) {
	cond, args := `is_deleted = 0`, []any{}
	if f.ExtractStatus != "" {
		cond += ` AND extract_status = ?`
		args = append(args, f.ExtractStatus)
	}
	if f.Decision != "" {
		cond += ` AND decision = ?`
		args = append(args, f.Decision)
	}

	var total int64
	if err := s.client.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM t_virtue_case_proposal WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计 %s 失败: %w", caseProposalTable, err)
	}

	rows, err := s.client.QueryContext(ctx,
		`SELECT `+caseProposalColumns+` FROM t_virtue_case_proposal WHERE `+cond+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(slices.Clone(args), f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("查询 %s 失败: %w", caseProposalTable, err)
	}
	defer rows.Close()

	out := make([]proposal.CaseProposal, 0, 8)
	for rows.Next() {
		p, err := scanCaseProposal(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *p)
	}
	return out, total, rows.Err()
}

func (s *Store) ListThemeProposals(ctx context.Context, caseID int64) ([]proposal.ThemeProposal, error) {
	return s.queryThemeProposals(ctx, `WHERE case_proposal_id = ?`, caseID)
}

func (s *Store) ListThemeProposalsByCases(ctx context.Context, caseIDs []int64) (map[int64][]proposal.ThemeProposal, error) {
	byCase := make(map[int64][]proposal.ThemeProposal, len(caseIDs))
	if len(caseIDs) == 0 {
		return byCase, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(caseIDs)), ",")
	args := make([]any, 0, len(caseIDs))
	for _, id := range caseIDs {
		args = append(args, id)
	}
	items, err := s.queryThemeProposals(ctx, fmt.Sprintf(`WHERE case_proposal_id IN (%s)`, placeholders), args...)
	if err != nil {
		return nil, err
	}
	for _, t := range items {
		byCase[t.CaseProposalID] = append(byCase[t.CaseProposalID], t)
	}
	return byCase, nil
}

func (s *Store) queryThemeProposals(ctx context.Context, where string, args ...any) ([]proposal.ThemeProposal, error) {
	rows, err := s.client.QueryContext(ctx,
		`SELECT id, case_proposal_id, mention_name, quote, kind, theme_id, parent_id, reason, recall_candidates, decision, created_at, updated_at, is_deleted
		 FROM t_virtue_theme_proposal `+where+` AND is_deleted = 0 ORDER BY id`, args...)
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

const graphLockSQL = `SELECT COALESCE(SUM(extract_status = 'RUNNING'), 0),
	COALESCE(SUM(decision = 'PENDING' AND extract_status = 'DONE'), 0)
	FROM t_virtue_case_proposal WHERE is_deleted = 0`

func (s *Store) GraphLock(ctx context.Context) (running int64, pending int64, err error) {
	return scanGraphLock(s.client.QueryRowContext(ctx, graphLockSQL))
}

func scanGraphLock(row *sql.Row) (running int64, pending int64, err error) {
	err = row.Scan(&running, &pending)
	if err != nil {
		return 0, 0, fmt.Errorf("查询图谱锁失败: %w", err)
	}
	return running, pending, nil
}
