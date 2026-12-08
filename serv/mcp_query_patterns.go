package serv

type QueryPattern struct {
	Name              string `json:"name"`
	Title             string `json:"title"`
	Question          string `json:"question"`
	Rule              string `json:"rule"`
	Why               string `json:"why"`
	WrongExample      string `json:"wrong_example,omitempty"`
	WrongReason       string `json:"wrong_reason,omitempty"`
	RightExample      string `json:"right_example"`
	AutoTraversalNote string `json:"auto_traversal_note,omitempty"`
}
