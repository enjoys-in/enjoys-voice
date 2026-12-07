package acd

import (
	"slices"
	"strings"
	"time"
)

type Strategy string

const (
	LongestIdle Strategy = "longest-idle"
	RoundRobin  Strategy = "round-robin"
	Sequential  Strategy = "sequential"
	RingAll     Strategy = "ring-all"
)

// Strategies lists every distribution strategy.
var Strategies = []Strategy{LongestIdle, RoundRobin, Sequential, RingAll}

// ConfigVersionKey changes whenever a queue is saved, so every engine and
// API instance reloads its queue catalog.
const ConfigVersionKey = "acd:config:version"

// Overflow types: where a caller goes when nobody answers in time.
const (
	OverflowExtension = "extension"
	OverflowVoicemail = "voicemail"
	OverflowQueue     = "queue"
	OverflowIVR       = "ivr"
)

// Target is an agent to ring for a caller, at their registered contact.
type Target struct {
	Ext     string
	Contact string
}

type Overflow struct {
	Type   string
	Target string
}

// Queue is a configured call queue and its roster in distribution order.
// Zero durations use the engine defaults; Announce 0 turns position and
// wait announcements off.
type Queue struct {
	ID            string
	Name          string
	Strategy      Strategy
	Agents        []string
	Skills        map[string][]string
	MOH           string
	RingTimeout   time.Duration
	MaxWait       time.Duration
	WrapUp        time.Duration
	Announce      time.Duration
	OfferCallback bool
	Overflow      Overflow
}

// HasSkills reports whether agent ext has every skill in need.
func (q Queue) HasSkills(ext string, need []string) bool {
	have := q.Skills[ext]
	for _, s := range need {
		if !slices.Contains(have, s) {
			return false
		}
	}
	return true
}

// ParseSkills splits a comma-separated skill list into lowercase skills.
func ParseSkills(raw string) []string {
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// ParseQueues reads the legacy QUEUES env: entries separated by ";", each
// "id:Name:ext1,ext2[:strategy]". Entries without an id or agents are
// skipped.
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
		case RoundRobin, Sequential, RingAll:
			q.Strategy = s
		default:
			q.Strategy = LongestIdle
		}
		out = append(out, q)
	}
	return out
}
