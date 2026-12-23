package ado

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// siblingRunner fails the "runs show" call as soon as the timeline call is running, and makes the timeline call wait until its context ends.
type siblingRunner struct {
	timelineStarted chan struct{}
	timelineEnded   chan error
}

func (s *siblingRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "timeline") {
		close(s.timelineStarted)
		<-ctx.Done()
		s.timelineEnded <- ctx.Err()
		return nil, errors.New("signal: killed") // what exec reports for a killed process
	}
	<-s.timelineStarted
	return nil, errors.New("boom: runs show failed")
}

func TestBuildCancelsTheOtherCallWhenOneFails(t *testing.T) {
	r := &siblingRunner{timelineStarted: make(chan struct{}), timelineEnded: make(chan error, 1)}
	done := make(chan error, 1)
	go func() {
		_, err := NewClient(r, "", "Demo").Build(context.Background(), PR{}, 7)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("the first error is reported, not the kill of the other call: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Build waited for the second call instead of cancelling it")
	}
	if err := <-r.timelineEnded; !errors.Is(err, context.Canceled) {
		t.Fatalf("the timeline call must be cancelled: %v", err)
	}
}
