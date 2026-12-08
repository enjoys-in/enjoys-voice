package ivr

import (
	"encoding/json"
	"fmt"
	"strings"
)

type Flow struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Extension string `json:"extension"`
	Enabled   bool   `json:"enabled"`
	// Owner is the user who owns the flow; calls it sends to phone numbers
	// are billed to them.
	Owner string `json:"owner,omitempty"`
	// Voice speaks the flow's text prompts; empty is the workspace default.
	Voice Voice  `json:"voice,omitzero"`
	Nodes []Node `json:"nodes"`
	Edges []Edge `json:"edges"`

	index map[string]*Node
}

type Node struct {
	ID   string          `json:"id"`
	Type string          `json:"type,omitempty"`
	Data json.RawMessage `json:"data"`
}

type Edge struct {
	ID           string `json:"id,omitempty"`
	Source       string `json:"source"`
	Target       string `json:"target"`
	SourceHandle string `json:"sourceHandle,omitempty"`
}

type Prompt struct {
	Mode      string `json:"mode"`
	Text      string `json:"text,omitempty"`
	AudioFile string `json:"audioFile,omitempty"`
	// Provider and Voice override the flow's voice for this prompt.
	Provider string `json:"provider,omitempty"`
	Voice    string `json:"voice,omitempty"`
}

func ParseFlow(id, name, extension string, enabled bool, graph []byte) (*Flow, error) {
	f := &Flow{ID: id, Name: name, Extension: extension, Enabled: enabled}
	if len(graph) > 0 && string(graph) != "null" {
		var g struct {
			Nodes []Node `json:"nodes"`
			Edges []Edge `json:"edges"`
		}
		if err := json.Unmarshal(graph, &g); err != nil {
			return nil, fmt.Errorf("ivr: flow %s: %w", id, err)
		}
		f.Nodes, f.Edges = g.Nodes, g.Edges
	}
	return f, nil
}

func (n *Node) Kind() string {
	var k struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(n.Data, &k) == nil && k.Kind != "" {
		return k.Kind
	}
	return n.Type
}

func decode[T any](n *Node) T {
	var v T
	_ = json.Unmarshal(n.Data, &v)
	return v
}

func (f *Flow) Start() *Node {
	for i := range f.Nodes {
		if f.Nodes[i].Kind() == "start" {
			return &f.Nodes[i]
		}
	}
	return nil
}

func (f *Flow) Node(id string) *Node {
	if f.index == nil {
		f.index = make(map[string]*Node, len(f.Nodes))
		for i := range f.Nodes {
			f.index[f.Nodes[i].ID] = &f.Nodes[i]
		}
	}
	return f.index[id]
}

// Next is the target of the first edge leaving nodeID; a non-empty handle
// restricts it to that source handle (menu option or branch name).
func (f *Flow) Next(nodeID, handle string) string {
	for _, e := range f.Edges {
		if e.Source == nodeID && (handle == "" || e.SourceHandle == handle) {
			return e.Target
		}
	}
	return ""
}

func (f *Flow) OutEdges(nodeID string) []Edge {
	var out []Edge
	for _, e := range f.Edges {
		if e.Source == nodeID {
			out = append(out, e)
		}
	}
	return out
}

// flexString accepts a JSON string or number (the builder writes either).
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*f = flexString(s)
		return nil
	}
	*f = flexString(strings.Trim(string(b), " "))
	return nil
}
