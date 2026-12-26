// Package turns makes work that needs much time or memory wait for other work of its kind, so that no agent can keep the owner or
// another agent waiting for long.
package turns

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrBusy means that others were at work for longer than the caller wanted to wait.
var ErrBusy = errors.New("busy with other requests of this kind: try again in a moment")

// Turns lets a fixed number work at the same time. Those who wait come in their order.
type Turns chan struct{}

// New returns Turns for this many at the same time.
func New(atOnce int) Turns { return make(Turns, atOnce) }

// Take waits for a turn, at most as long as patience. The caller must call done after the work.
func (t Turns) Take(ctx context.Context, patience time.Duration) (done func(), err error) {
	done = func() { <-t }
	select { // First alone: with several choices, Go takes any of those that are ready.
	case t <- struct{}{}:
		return done, nil
	default:
	}
	select {
	case t <- struct{}{}:
		return done, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(patience):
		return nil, ErrBusy
	}
}

// Queue is for one kind of work. The owner never waits for an agent here. All agents together have one turn, and each of them waits
// for it with one request at a time, so many requests of one agent count no more than one of another.
type Queue struct {
	owner, agents Turns
	ofAgent       *ByAgent
}

// NewQueue returns a Queue in which the owner can do this many things at the same time.
func NewQueue(ownerAtOnce int) *Queue {
	return &Queue{owner: New(ownerAtOnce), agents: New(1), ofAgent: NewByAgent(1)}
}

// Take is Turns.Take for the agent with this name, or for the owner if it is empty.
func (q *Queue) Take(ctx context.Context, agent string, patience time.Duration) (done func(), err error) {
	if agent == "" {
		return q.owner.Take(ctx, patience)
	}
	end := time.Now().Add(patience)
	leaveOwn, err := q.ofAgent.Of(agent).Take(ctx, patience)
	if err != nil {
		return nil, err
	}
	leaveAgents, err := q.agents.Take(ctx, time.Until(end))
	if err != nil {
		leaveOwn()
		return nil, err
	}
	return func() {
		leaveAgents()
		leaveOwn()
	}, nil
}

// ByAgent has Turns for each agent apart, so that no agent waits for another one.
type ByAgent struct {
	atOnce int
	mutex  sync.Mutex
	turns  map[string]Turns // By the name of the agent. The owner makes the agents, so there are few.
}

// NewByAgent returns a ByAgent in which each agent can do this many things at the same time.
func NewByAgent(atOnce int) *ByAgent { return &ByAgent{atOnce: atOnce, turns: map[string]Turns{}} }

// Of returns the Turns of the agent with this name.
func (b *ByAgent) Of(agent string) Turns {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	if b.turns[agent] == nil {
		b.turns[agent] = New(b.atOnce)
	}
	return b.turns[agent]
}
