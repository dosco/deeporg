package serv

// FixQueryErrorResult is the structured tool-result envelope for fix_query_error.
type FixQueryErrorResult struct {
	Title         string   `json:"title"`
	GuideMarkdown string   `json:"guide_markdown"`
	Kind          string   `json:"kind"`
	Diagnosis     string   `json:"diagnosis"`
	RepairedQuery string   `json:"repaired_query,omitempty"`
	FollowUpTools []string `json:"follow_up_tools,omitempty"`
}
