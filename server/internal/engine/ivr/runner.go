package ivr

import (
	"context"
	"fmt"
	"log/slog"
)

const (
	maxHops  = 50
	maxJumps = 5
)

// Outcome tells the runner where to go after a node: the next node ID
// ("" ends the flow as completed), a final result, or another flow.
type Outcome struct {
	next string
	end  Result
	jump *Flow
}

func next(id string) Outcome { return Outcome{next: id} }
func end(r Result) Outcome   { return Outcome{end: r} }
func jump(f *Flow) Outcome   { return Outcome{jump: f} }

type Executor func(ctx context.Context, n *Node, s *State) Outcome

type Runner struct {
	executors map[string]Executor
}

func NewRunner() *Runner {
	r := &Runner{executors: make(map[string]Executor)}
	r.Register("start", startNode)
	r.Register("play", playNode)
	r.Register("menu", menuNode)
	r.Register("collect", collectNode)
	r.Register("condition", conditionNode)
	r.Register("set_variable", setVariableNode)
	r.Register("business_hours", businessHoursNode)
	r.Register("goto_flow", gotoFlowNode)
	r.Register("transfer", transferNode)
	r.Register("queue", queueNode)
	r.Register("voicemail", voicemailNode)
	r.Register("meeting_join", meetingJoinNode)
	r.Register("conference_join", conferenceJoinNode)
	r.Register("ai_agent", aiAgentNode)
	r.Register("email", emailNode)
	r.Register("webhook", webhookNode)
	r.Register("hangup", hangupNode)
	return r
}

func (r *Runner) Register(kind string, e Executor) {
	if _, dup := r.executors[kind]; dup {
		panic(fmt.Sprintf("ivr: node kind %q registered twice", kind))
	}
	r.executors[kind] = e
}

func (r *Runner) Run(ctx context.Context, flow *Flow, call Call, media Media, svc Services) Result {
	if svc.Log == nil {
		svc.Log = slog.Default()
	}
	log := svc.Log.With("call_id", call.ID)
	s := newState(flow, call, media, svc)

	current := flow.Start()
	if current == nil {
		log.Warn("ivr flow has no start node", "flow", flow.Name)
		return Failed
	}
	jumps := 0
	for hop := 0; hop < maxHops; hop++ {
		if media.HungUp() || ctx.Err() != nil {
			return Hangup
		}
		exec, ok := r.executors[current.Kind()]
		if !ok {
			log.Warn("ivr unknown node kind", "kind", current.Kind(), "node", current.ID)
			return Failed
		}

		out := exec(ctx, current, s)
		switch {
		case out.end != "":
			return out.end
		case out.jump != nil:
			jumps++
			start := out.jump.Start()
			if jumps > maxJumps || start == nil {
				log.Warn("ivr cannot enter flow", "flow", out.jump.Name, "jumps", jumps)
				return Failed
			}
			log.Info("ivr jump", "from", s.flow.Name, "to", out.jump.Name)
			s.flow, current = out.jump, start
		case out.next == "":
			return Completed
		default:
			if current = s.flow.Node(out.next); current == nil {
				return Completed
			}
		}
	}
	log.Warn("ivr flow exceeded hop limit", "flow", s.flow.Name, "hops", maxHops)
	return Failed
}
