package noderev

// Dispatch selects one operation from a freshly authenticated revision.
// It conveys no authority. An empty operation requests observation only.
type Dispatch struct {
	Node         string `json:"node"`
	VMID         int    `json:"vmid"`
	Registration string `json:"registration"`
	Serial       int64  `json:"serial"`
	Operation    string `json:"operation"`
	Attempt      int    `json:"attempt"`
}
