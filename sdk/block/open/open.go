// Package open defines open-claim and open-method request/response types matching API rev 64.
package open

// Claim mirrors flavor open[] entries in block_creator.list.
type Claim struct {
	Types []string `json:"types"`
	Rank  string   `json:"rank,omitempty"`
	Many  bool     `json:"many,omitempty"`
}

// Item describes one file or directory passed to a block's open method.
type Item struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
	Path string `json:"path,omitempty"`
	Size *int64 `json:"size,omitempty"`
}

// Args is the input shape for a block's open method.
type Args struct {
	Items []Item `json:"items,omitempty"`
	Index int    `json:"index,omitempty"`
}

// Result is the output shape for a block's open method.
type Result struct {
	Declined bool `json:"declined,omitempty"`
}
