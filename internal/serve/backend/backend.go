package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/LiuAnzheng/virtue-graph/internal/mysqlstore"
	"github.com/LiuAnzheng/virtue-graph/internal/neo4jstore"
	"github.com/LiuAnzheng/virtue-graph/internal/proposal"
	"github.com/LiuAnzheng/virtue-graph/internal/theme"
)

type extractor interface {
	Extract(context.Context, int64) error
}

func Endpoints() []string {
	return []string{
		"POST /backend/proposals       提交案例, 异步生成提案(图谱锁定时返回 409)",
		"GET  /backend/proposals       提案列表, 可按 extract_status、decision 筛选, limit/offset 分页",
		"GET  /backend/proposals/{id}  提案详情(轮询流水线进度)",
		"POST /backend/proposals/{id}/approve  整案通过（不含图谱同步）",
		"POST /backend/proposals/{id}/reject   整案驳回",
		"GET  /backend/graph-lock      图谱修改锁查询",
		"GET  /backend/graph           获取全量图谱",
	}
}

func Register(mux *http.ServeMux, store *mysqlstore.Store, graph *neo4jstore.Store, pipeline extractor) {
	mux.HandleFunc("POST /backend/proposals", postProposal(store, pipeline))
	mux.HandleFunc("GET /backend/proposals", listProposals(store))
	mux.HandleFunc("GET /backend/proposals/{id}", getProposal(store))
	mux.HandleFunc("POST /backend/proposals/{id}/approve", reviewProposal(store, "APPROVED"))
	mux.HandleFunc("POST /backend/proposals/{id}/reject", reviewProposal(store, "REJECTED"))
	mux.HandleFunc("GET /backend/graph-lock", graphLock(store))
	mux.HandleFunc("GET /backend/graph", getGraph(graph))
}

func postProposal(store *mysqlstore.Store, pipeline extractor) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Content    string `json:"content"`
			SourceDoc  string `json:"source_doc"`
			SourcePage string `json:"source_page"`
			SourceURL  string `json:"source_url"`
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || json.Unmarshal(body, &req) != nil {
			writeError(w, http.StatusBadRequest, "请提交不超过 1 MiB 的合法 JSON")
			return
		}
		if strings.TrimSpace(req.Content) == "" {
			writeError(w, http.StatusBadRequest, "content 为空")
			return
		}
		p := proposal.CaseProposal{
			Content:       req.Content,
			SourceDoc:     strings.TrimSpace(req.SourceDoc),
			SourcePage:    strings.TrimSpace(req.SourcePage),
			SourceURL:     strings.TrimSpace(req.SourceURL),
			ExtractStatus: "RUNNING",
			Decision:      "PENDING",
		}
		if err := store.CreateCaseProposal(r.Context(), &p, r.URL.Query().Get("confirm_source") == "true"); err != nil {
			writeProposalError(w, err)
			return
		}
		go extractProposal(store, pipeline, p.ID)
		writeJSON(w, newCaseProposalView(&p, nil))
	}
}

func extractProposal(store *mysqlstore.Store, pipeline extractor, id int64) {
	ctx, cancel := context.WithTimeout(context.Background(), extractionTimeout)
	defer cancel()
	var err error
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("抽取发生异常: %v", e)
		}
		if err == nil {
			return
		}
		log.Printf("提案 %d 流水线失败: %v", id, err)
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := store.FailExtraction(cleanup, id); err != nil {
			log.Printf("提案 %d 标记 FAILED 失败: %v", id, err)
		}
	}()
	err = pipeline.Extract(ctx, id)
}

func reviewProposal(store *mysqlstore.Store, decision string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "id 非法")
			return
		}
		if err := store.ReviewCaseProposal(r.Context(), id, decision); err != nil {
			writeProposalError(w, err)
			return
		}
		writeJSON(w, map[string]any{"id": id, "decision": decision})
	}
}

func writeProposalError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, proposal.ErrInvalidSource):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, mysqlstore.ErrProposalNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, mysqlstore.ErrNotPending):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, mysqlstore.ErrGraphLocked):
		writeConflict(w, "GRAPH_LOCKED", err)
	case errors.Is(err, mysqlstore.ErrDuplicateContent):
		writeConflict(w, "DUPLICATE_CONTENT", err)
	case errors.Is(err, mysqlstore.ErrDuplicateSource):
		writeConflict(w, "DUPLICATE_SOURCE", err)
	default:
		log.Printf("提案写入失败: %v", err)
		writeError(w, http.StatusInternalServerError, "提案写入失败")
	}
}

func getProposal(store *mysqlstore.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "id 非法")
			return
		}
		p, err := store.GetCaseProposal(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if p == nil {
			writeError(w, http.StatusNotFound, "提案不存在")
			return
		}
		themes, err := store.ListThemeProposals(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, newCaseProposalView(p, themes))
	}
}

func listProposals(store *mysqlstore.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, err := parseListFilter(r.URL.Query())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		items, total, err := store.ListCaseProposals(r.Context(), f)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		ids := make([]int64, 0, len(items))
		for i := range items {
			ids = append(ids, items[i].ID)
		}
		themes, err := store.ListThemeProposalsByCases(r.Context(), ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		views := make([]caseProposalView, 0, len(items))
		for i := range items {
			views = append(views, newCaseProposalView(&items[i], themes[items[i].ID]))
		}
		writeJSON(w, map[string]any{"total": total, "items": views})
	}
}

const (
	defaultListLimit = 20
	maxListLimit     = 100
)

var (
	listExtractStatuses = []string{"RUNNING", "DONE", "FAILED"}
	listDecisions       = []string{"PENDING", "APPROVED", "REJECTED"}
)

func parseListFilter(q url.Values) (mysqlstore.CaseProposalFilter, error) {
	f := mysqlstore.CaseProposalFilter{Limit: defaultListLimit}
	f.ExtractStatus = q.Get("extract_status")
	if f.ExtractStatus != "" && !slices.Contains(listExtractStatuses, f.ExtractStatus) {
		return f, fmt.Errorf("extract_status 非法")
	}
	f.Decision = q.Get("decision")
	if f.Decision != "" && !slices.Contains(listDecisions, f.Decision) {
		return f, fmt.Errorf("decision 非法")
	}
	var err error
	if f.Limit, err = queryInt(q, "limit", defaultListLimit, 1, maxListLimit); err != nil {
		return f, err
	}
	if f.Offset, err = queryInt(q, "offset", 0, 0, math.MaxInt32); err != nil {
		return f, err
	}
	return f, nil
}

func queryInt(q url.Values, key string, def, min, max int) (int, error) {
	s := q.Get(key)
	if s == "" {
		return def, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < min || n > max {
		return 0, fmt.Errorf("%s 非法", key)
	}
	return n, nil
}

func graphLock(store *mysqlstore.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		running, pending, err := store.GraphLock(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, map[string]any{
			"locked":  running > 0 || pending > 0,
			"running": running,
			"pending": pending,
		})
	}
}

func getGraph(graph *neo4jstore.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		g, err := graph.FullGraph(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, newGraphView(g))
	}
}

type graphView struct {
	Nodes []graphNodeView `json:"nodes"`
	Edges []graphEdgeView `json:"edges"`
}

type graphNodeView struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

type graphEdgeView struct {
	Source   int64  `json:"source"` // 子主题 id
	Target   int64  `json:"target"` // 上位主题 id
	Relation string `json:"relation"`
}

func newGraphView(g theme.Graph) graphView {
	v := graphView{
		Nodes: make([]graphNodeView, 0, len(g.Nodes)),
		Edges: make([]graphEdgeView, 0, len(g.Edges)),
	}
	for _, n := range g.Nodes {
		v.Nodes = append(v.Nodes, graphNodeView{ID: n.ID, Name: n.Name, Aliases: n.Aliases})
	}
	for _, e := range g.Edges {
		v.Edges = append(v.Edges, graphEdgeView{Source: e.SourceID, Target: e.TargetID, Relation: "BROADER"})
	}
	return v
}

type caseProposalView struct {
	ID            int64               `json:"id"`
	ExtractStatus string              `json:"extract_status"`
	Decision      string              `json:"decision"`
	Synced        bool                `json:"synced"`
	Content       string              `json:"content"`
	SourceDoc     string              `json:"source_doc"`
	SourcePage    string              `json:"source_page"`
	SourceURL     string              `json:"source_url"`
	ReviewedAt    *time.Time          `json:"reviewed_at"`
	Themes        []themeProposalView `json:"themes"`
}

type themeProposalView struct {
	ID               int64   `json:"id"`
	MentionName      string  `json:"mention_name"`
	Quote            string  `json:"quote"`
	Kind             string  `json:"kind"`
	ThemeID          int64   `json:"theme_id"`
	ParentID         int64   `json:"parent_id"`
	Reason           string  `json:"reason"`
	RecallCandidates []int64 `json:"recall_candidates"`
	Decision         string  `json:"decision"`
}

func newCaseProposalView(p *proposal.CaseProposal, themes []proposal.ThemeProposal) caseProposalView {
	v := caseProposalView{
		ID:            p.ID,
		ExtractStatus: p.ExtractStatus,
		Decision:      p.Decision,
		Synced:        p.Synced,
		Content:       p.Content,
		SourceDoc:     p.SourceDoc,
		SourcePage:    p.SourcePage,
		SourceURL:     p.SourceURL,
		ReviewedAt:    p.ReviewedAt,
		Themes:        make([]themeProposalView, 0, len(themes)),
	}
	for _, t := range themes {
		rc := t.RecallCandidates
		if rc == nil {
			rc = []int64{}
		}
		v.Themes = append(v.Themes, themeProposalView{
			ID:               t.ID,
			MentionName:      t.MentionName,
			Quote:            t.Quote,
			Kind:             t.Kind,
			ThemeID:          t.ThemeID,
			ParentID:         t.ParentID,
			Reason:           t.Reason,
			RecallCandidates: rc,
			Decision:         t.Decision,
		})
	}
	return v
}

func writeConflict(w http.ResponseWriter, code string, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error(), "code": code})
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
