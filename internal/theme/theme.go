package theme

import "time"

type Theme struct {
	ID          int64     // id
	Name        string    // name
	Aliases     []string  // aliases
	ParentID    int64     // parent_id，0 表示根
	SourceDoc   string    // source_doc
	SourceQuote string    // source_quote
	CreatedAt   time.Time // created_at
	UpdatedAt   time.Time // updated_at
	IsDeleted   int64     // is_deleted，0=未删除，非0=删除时的unix时间戳
}

type Graph struct {
	Nodes []Node
	Edges []Edge
}

type Node struct {
	ID      int64
	Name    string
	Aliases []string
}

type Edge struct {
	SourceID int64 // 子主题 id
	TargetID int64 // 上位主题 id
}
