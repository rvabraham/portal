// Package dragdrop defines drag and drop payload types matching API rev 64.
package dragdrop

// MaxInlineDataBytes is the maximum combined size of base64-decoded Item.Data in one drag/drop.
const MaxInlineDataBytes = 64 * 1024

// Point is a zero-based cell coordinate inside a terminal-mode block.
type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// Item describes a dragged or dropped file, directory, or inline data item.
type Item struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
	Size *int64 `json:"size,omitempty"`
	Path string `json:"path,omitempty"`
	Data string `json:"data,omitempty"`
	Ref  string `json:"ref,omitempty"`
}

// SendSpec requests streaming of an item's content to a target data ref.
type SendSpec struct {
	Item int    `json:"item"`
	Ref  string `json:"ref"`
}

// DropArgs is the input shape for a block's drop method.
type DropArgs struct {
	At    *Point `json:"at,omitempty"`
	Items []Item `json:"items,omitempty"`
}

// DropResult is the output shape for a block's drop method.
type DropResult struct {
	Send []SendSpec `json:"send,omitempty"`
}
