package acd

import "strings"

type Strategy string

const (
	LongestIdle Strategy = "longest-idle"
	RoundRobin  Strategy = "round-robin"
	Sequential  Strategy = "sequential"
)

// Queue is a configured call queue and its roster in distribution order.
type Queue struct {
	ID       string
	Name     string
	Strategy Strategy
	Agents   []string
}

// ParseQueues reads QUEUES as the Node engine does: entries separated by
// ";", each "id:Name:ext1,ext2[:strategy]". Entries without an id or agents
// are skipped.
func ParseQueues(raw string) []Queue {
	var out []Queue
	for _, entry := range strings.Split(raw, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		for len(parts) < 4 {
			parts = append(parts, "")
		}
		q := Queue{ID: strings.ToLower(strings.TrimSpace(parts[0])), Name: strings.TrimSpace(parts[1])}
		for _, a := range strings.Split(parts[2], ",") {
			if a = strings.TrimSpace(a); a != "" {
				q.Agents = append(q.Agents, a)
			}
		}
		if q.ID == "" || len(q.Agents) == 0 {
			continue
		}
		if q.Name == "" {
			q.Name = q.ID
		}
		switch s := Strategy(strings.ToLower(strings.TrimSpace(parts[3]))); s {
		case RoundRobin, Sequential:
			q.Strategy = s
		default:
			q.Strategy = LongestIdle
		}
		out = append(out, q)
	}
	return out
}
