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
