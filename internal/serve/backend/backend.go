package backend

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LiuAnzheng/virtue-graph/internal/mysqlstore"
	"github.com/LiuAnzheng/virtue-graph/internal/proposal"
	"github.com/LiuAnzheng/virtue-graph/internal/serve/backend/proposalpipeline"
)

func Endpoints() []string {
	return []string{
		"POST /backend/proposals       提交案例, 异步生成提案",
		"GET  /backend/proposals/{id}  提案详情(轮询流水线进度)",
		"GET  /backend/graph-lock      图谱修改锁查询",
		"GET  /backend/graph           获取全量图谱(未实现, 501)",
		"     /backend/…               其余路径(未实现, 501)",
	}
}

func Register(mux *http.ServeMux, store *mysqlstore.Store, pipeline *proposalpipeline.Pipeline) {
	mux.HandleFunc("POST /backend/proposals", postProposal(store, pipeline))
	mux.HandleFunc("GET /backend/proposals/{id}", getProposal(store))
	mux.HandleFunc("GET /backend/graph-lock", graphLock(store))
	mux.HandleFunc("/backend/", notImplemented)
}

func postProposal(store *mysqlstore.Store, pipeline *proposalpipeline.Pipeline) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Content    string `json:"content"`
			SourceDoc  string `json:"source_doc"`
			SourcePage string `json:"source_page"`
			SourceURL  string `json:"source_url"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "请求体不是合法 JSON: "+err.Error())
			return
		}
		if strings.TrimSpace(req.Content) == "" {
			writeError(w, http.StatusBadRequest, "content 为空")
			return
		}
		if strings.TrimSpace(req.SourceDoc) == "" && strings.TrimSpace(req.SourceURL) == "" {
			writeError(w, http.StatusBadRequest, "source_doc 和 source_url 至少填一个")
			return
		}
		p := proposal.CaseProposal{
			Content:       req.Content,
			SourceDoc:     req.SourceDoc,
			SourcePage:    req.SourcePage,
			SourceURL:     req.SourceURL,
			ExtractStatus: "RUNNING",
			Decision:      "PENDING",
		}
		if err := store.CreateCaseProposal(r.Context(), &p); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := pipeline.Extract(ctx, p.ID); err != nil {
				log.Printf("提案 %d 流水线失败: %v", p.ID, err)
			}
		}()
		writeJSON(w, newCaseProposalView(&p, nil))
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
		})
	}
	return v
}

func notImplemented(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusNotImplemented)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "not implemented", "path": r.URL.Path})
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
