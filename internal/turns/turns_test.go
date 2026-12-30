package turns

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func take(t *testing.T, queue *Queue, agent string) (done func()) {
	t.Helper()
	done, err := queue.Take(t.Context(), agent, 0)
	if err != nil {
		t.Fatalf("%q gets no turn: %v", agent, err)
	}
	return done
}

func requireBusy(t *testing.T, queue *Queue, agent string) {
	t.Helper()
	if _, err := queue.Take(t.Context(), agent, time.Millisecond); err != ErrBusy {
		t.Errorf("%q does not wait: %v", agent, err)
	}
}

func TestTurns(t *testing.T) {
	turns := New(2)
	for range 100 {
		first, err := turns.Take(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		second, err := turns.Take(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := turns.Take(t.Context(), time.Millisecond); err != ErrBusy {
			t.Fatalf("two have a turn already: %v", err)
		}
		first()
		second()
	}
}

func TestOwnerAndAgentsDoNotWaitForEachOther(t *testing.T) {
	queue := NewQueue(2)
	for range 3 { // Nothing is left over from the round before, also not from those who gave up.
		agent := take(t, queue, "first")
		requireBusy(t, queue, "first")
		requireBusy(t, queue, "second")
		owner, again := take(t, queue, ""), take(t, queue, "")
		requireBusy(t, queue, "")
		agent()
		take(t, queue, "second")()
		owner()
		again()
	}
}

// With 20 requests of one agent before it, a request of another one is the next but one.
func TestOneAgentDoesNotKeepAnotherWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := NewQueue(1)
		var order []string
		work := func(agent string) {
			done, err := queue.Take(t.Context(), agent, time.Hour)
			if err != nil {
				t.Error(err)
				return
			}
			order = append(order, agent)
			time.Sleep(time.Second)
			done()
		}
		for range 20 {
			go work("busy")
		}
		synctest.Wait()
		go work("other")
		time.Sleep(time.Minute)
		synctest.Wait()
		if position := slices.Index(order, "other"); len(order) != 21 || position != 1 {
			t.Errorf("the other agent is number %d of %d", position+1, len(order))
		}
	})
}

func TestPatienceIsForBothWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := NewQueue(1)
		leaveOwn, _ := queue.ofAgent.Of("slow").Take(t.Context(), 0)
		take(t, queue, "other")
		started := time.Now()
		go func() {
			time.Sleep(6 * time.Second)
			leaveOwn()
		}()
		if _, err := queue.Take(t.Context(), "slow", 10*time.Second); err != ErrBusy || time.Since(started) != 10*time.Second {
			t.Errorf("got %v after %v", err, time.Since(started))
		}
	})
}

func TestWaitingEndsWithItsContext(t *testing.T) {
	queue := NewQueue(1)
	defer take(t, queue, "first")()
	for _, agent := range []string{"first", "second"} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := queue.Take(ctx, agent, time.Hour); !errors.Is(err, context.Canceled) {
			t.Errorf("%q: got %v", agent, err)
		}
	}
}
