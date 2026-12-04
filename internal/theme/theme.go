package theme

type Theme struct {
	ID          int64    // id
	Name        string   // name
	Aliases     []string // aliases
	ParentID    int64    // parent_id，0 表示根
	SourceDoc   string   // source_doc
	SourceQuote string   // source_quote
}
