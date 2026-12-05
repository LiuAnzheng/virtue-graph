package proposal

import "time"

type CaseProposal struct {
	ID            int64      // id
	Content       string     // content，案例原文
	SourceDoc     string     // source_doc
	SourcePage    string     // source_page
	SourceURL     string     // source_url
	ExtractStatus string     // extract_status，RUNNING=流水线抽取中 DONE=抽取完成 FAILED=抽取失败
	Decision      string     // decision，PENDING/APPROVED/REJECTED
	Synced        bool       // synced，true=图谱已同步
	ReviewedAt    *time.Time // reviewed_at，nil=未审批
	CreatedAt     time.Time  // created_at
	UpdatedAt     time.Time  // updated_at
	IsDeleted     int64      // is_deleted，0=未删除，非0=删除时的unix时间戳
}

type ThemeProposal struct {
	ID               int64     // id
	CaseProposalID   int64     // case_proposal_id
	MentionName      string    // mention_name，抽取的美德名
	Quote            string    // quote，体现美德的原文片段
	Kind             string    // kind，MERGE=并入已有主题(作为别名) NEW=新主题
	ThemeID          int64     // theme_id，MERGE=并入的目标主题id，NEW=0
	ParentID         int64     // parent_id，NEW=建议上位主题id，0=待定
	Reason           string    // reason，精确命中或LLM给出的判定理由
	RecallCandidates []int64   // recall_candidates，向量召回的候选主题id
	Decision         string    // decision，PENDING/APPROVED/EDITED/REJECTED
	CreatedAt        time.Time // created_at
	UpdatedAt        time.Time // updated_at
	IsDeleted        int64     // is_deleted，0=未删除，非0=删除时的unix时间戳
}
