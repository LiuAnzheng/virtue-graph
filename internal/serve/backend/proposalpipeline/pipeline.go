package proposalpipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/LiuAnzheng/virtue-graph/internal/embedding"
	"github.com/LiuAnzheng/virtue-graph/internal/llm"
	"github.com/LiuAnzheng/virtue-graph/internal/mysqlstore"
	"github.com/LiuAnzheng/virtue-graph/internal/proposal"
	"github.com/LiuAnzheng/virtue-graph/internal/qdrantstore"
	"github.com/LiuAnzheng/virtue-graph/internal/theme"
)

const (
	pointLimit     = 30
	candidateLimit = 5
)

const extractSystem = `你从传统美德故事里抽取体现的美德。
对每个美德输出一个 JSON 对象:mention_name 是美德名,quote 是体现这个美德的一句连续原句。
quote 必须逐字来自原文，禁止改写、缩写或补写。`

const locateSystem = `你在为传统美德故事定位主题。候选主题以 JSON 数组给出，
每个候选有 id、name(规范名)、aliases(别名)、parent(上位主题名,根主题为空)。
对输入的美德 mention 输出一个 JSON 对象:
action 取 SAME_AS(mention 就是该主题本身,含其别名)、CHILD_OF(mention 是候选之外的新主题，所选候选是它的上位主题）、
NONE(mention 是新主题且候选里没有合适的上位)之一;theme_id 是所选候选的 id,action 为 NONE 时填 0;
reason 是一句话理由。只能从候选里选。`

type Pipeline struct {
	llm       *llm.Client
	embedding *embedding.Client
	mysql     *mysqlstore.Store
	qdrant    *qdrantstore.Store
}

func New(llmClient *llm.Client, embedClient *embedding.Client,
	mysqlStore *mysqlstore.Store, qdrantStore *qdrantstore.Store) *Pipeline {
	return &Pipeline{llm: llmClient, embedding: embedClient, mysql: mysqlStore, qdrant: qdrantStore}
}

type CaseProposal struct {
	Content string // 案例原文
	Themes  []ThemeProposal
}

type ProposalKind string

const (
	ProposalMerge ProposalKind = "MERGE" // 并入已有主题(作为别名)
	ProposalNew   ProposalKind = "NEW"   // 新主题
)

type ThemeProposal struct {
	MentionName string // 抽取出的美德名
	Quote       string // 体现它的原文片段
	Kind        ProposalKind
	ThemeID     int64         // MERGE：并入的目标主题id
	ParentID    int64         // NEW：建议上位主题id，0 = 待定
	Reason      string        // 直接命中、LLM给出的理由或未召回的说明
	Candidates  []theme.Theme // 该条目的候选主题，按相似度排序
}

type judgement struct {
	Action  string `json:"action"`
	ThemeID int64  `json:"theme_id"`
	Reason  string `json:"reason"`
}

// Propose处理一次案例提交: 抽取mention、校验quote、召回候选、判断归属, 返回提案
func (p *Pipeline) Propose(ctx context.Context, content string) (*CaseProposal, error) {
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("案例正文为空")
	}

	// 全量查询当前已有的Theme
	themes, err := p.mysql.ListThemes(ctx)
	if err != nil {
		return nil, err
	}

	var mentions []struct {
		MentionName string `json:"mention_name"`
		Quote       string `json:"quote"`
	}
	if err := p.llm.ChatJSON(ctx, extractSystem, content, &mentions); err != nil {
		return nil, err
	}

	// quote 必须是原文子串, 不合法的直接丢弃; 名称或别名唯一命中的mention直接采用, 不进归属判断
	compactContent := compactSpaces(content)
	proposals := make([]ThemeProposal, 0, len(mentions))
	var pending []int // 待归属判断的提案下标
	for _, m := range mentions {
		// quote非法, 直接丢弃
		if quote := compactSpaces(m.Quote); quote == "" || !strings.Contains(compactContent, quote) {
			continue
		}
		prop := ThemeProposal{
			MentionName: m.MentionName,
			Quote:       m.Quote,
			Kind:        ProposalNew,
		}
		if hit := exactMatch(themes, m.MentionName); len(hit) == 1 {
			prop.Kind = ProposalMerge
			prop.ThemeID = hit[0].ID
			prop.Reason = "名称或别名精确命中"
			prop.Candidates = []theme.Theme{hit[0]}
		} else {
			pending = append(pending, len(proposals))
		}
		proposals = append(proposals, prop)
	}

	// 为待判断提案召回候选: 向量化 mention 查 Qdrant, 按theme id去重
	byID := make(map[int64]theme.Theme, len(themes))
	for _, t := range themes {
		byID[t.ID] = t
	}
	if len(pending) > 0 {
		texts := make([]string, len(pending))
		for k, i := range pending {
			texts[k] = proposals[i].MentionName
		}
		vecs, err := p.embedding.Embed(ctx, texts)
		if err != nil {
			return nil, err
		}
		for k, i := range pending {
			pts, err := p.qdrant.SearchNearest(ctx, vecs[k], pointLimit)
			if err != nil {
				return nil, err
			}
			proposals[i].Candidates = dedupThemes(pts, byID, candidateLimit)
		}

		// 逐条判断, 每条只能在自己的候选里选
		for _, i := range pending {
			prop := &proposals[i]
			if len(prop.Candidates) == 0 {
				prop.Reason = "未召回到候选主题"
				continue
			}
			j, err := p.locate(ctx, *prop, byID)
			if err != nil {
				return nil, err
			}
			switch {
			case j.Action == "SAME_AS" && inCandidates(prop.Candidates, j.ThemeID):
				prop.Kind = ProposalMerge
				prop.ThemeID = j.ThemeID
			case j.Action == "CHILD_OF" && inCandidates(prop.Candidates, j.ThemeID):
				prop.ParentID = j.ThemeID
			}
			prop.Reason = j.Reason
		}
	}

	return &CaseProposal{Content: content, Themes: proposals}, nil
}

func (p *Pipeline) Extract(ctx context.Context, caseID int64) error {
	cp, err := p.mysql.GetCaseProposal(ctx, caseID)
	if err != nil {
		return err
	}
	if cp == nil {
		return fmt.Errorf("案例提案 %d 不存在", caseID)
	}
	result, err := p.Propose(ctx, cp.Content)
	if err != nil {
		if ferr := p.mysql.FailExtraction(ctx, caseID); ferr != nil {
			return fmt.Errorf("%v (标记 FAILED 也失败: %v)", err, ferr)
		}
		return err
	}
	themes := make([]proposal.ThemeProposal, 0, len(result.Themes))
	for _, tp := range result.Themes {
		themes = append(themes, proposal.ThemeProposal{
			CaseProposalID:   caseID,
			MentionName:      tp.MentionName,
			Quote:            tp.Quote,
			Kind:             string(tp.Kind),
			ThemeID:          tp.ThemeID,
			ParentID:         tp.ParentID,
			Reason:           tp.Reason,
			RecallCandidates: candidateIDs(tp.Candidates),
		})
	}
	return p.mysql.FinishExtraction(ctx, caseID, themes)
}

func candidateIDs(themes []theme.Theme) []int64 {
	ids := make([]int64, 0, len(themes))
	for _, t := range themes {
		ids = append(ids, t.ID)
	}
	return ids
}

// locate 让 LLM 在该提案自己的候选里判断归属
func (p *Pipeline) locate(ctx context.Context, prop ThemeProposal, byID map[int64]theme.Theme) (judgement, error) {
	type candidateView struct {
		ID      int64    `json:"id"`
		Name    string   `json:"name"`
		Aliases []string `json:"aliases"`
		Parent  string   `json:"parent"`
	}
	cs := make([]candidateView, 0, len(prop.Candidates))
	for _, t := range prop.Candidates {
		parent := ""
		if t.ParentID != 0 {
			parent = byID[t.ParentID].Name
		}
		cs = append(cs, candidateView{ID: t.ID, Name: t.Name, Aliases: t.Aliases, Parent: parent})
	}
	cj, err := json.Marshal(cs)
	if err != nil {
		return judgement{}, err
	}

	user := fmt.Sprintf("美德:%s\n原文:%s\n候选主题:%s", prop.MentionName, prop.Quote, cj)

	var j judgement
	err = p.llm.ChatJSON(ctx, locateSystem, user, &j)
	if err != nil {
		return judgement{}, err
	}
	return j, nil
}

// exactMatch 返回名称或别名等于 mention 的全部主题
func exactMatch(themes []theme.Theme, mention string) []theme.Theme {
	var hit []theme.Theme
	for _, t := range themes {
		if t.Name == mention || slices.Contains(t.Aliases, mention) {
			hit = append(hit, t)
		}
	}
	return hit
}

// dedupThemes 把向量点按主题 id 去重(保留最先出现的)，最多 limit 个主题
func dedupThemes(pts []qdrantstore.Point, byID map[int64]theme.Theme, limit int) []theme.Theme {
	var out []theme.Theme
	seen := map[int64]bool{}
	for _, pt := range pts {
		t, ok := byID[pt.ID]
		if !ok || seen[pt.ID] {
			continue
		}
		seen[pt.ID] = true
		out = append(out, t)
		if len(out) == limit {
			break
		}
	}
	return out
}

func inCandidates(candidates []theme.Theme, id int64) bool {
	for _, t := range candidates {
		if t.ID == id {
			return true
		}
	}
	return false
}

// compactSpaces去掉字符串里的全部空白字符, 用于quote的原文匹配
func compactSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
