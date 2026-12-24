package desktop

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// A temporary discovery failure is not a configuration change and must not
// cancel a worker that already holds a funded native invocation.
func TestDispatchKeepsActiveWorkerOnHostProbeFailure(t *testing.T) {
	ctx := t.Context()
	profile := testDispatchProfile("claude")
	engineer := &kanban.Engineer{ID: 41, RoleID: 38, Kind: kanban.EngineerReview}
	board := &kanban.Board{Engineers: []*kanban.Engineer{engineer}}
	var stopped atomic.Int32
	done := make(chan struct{})
	close(done)
	run := dispatchRun{
		config:    dispatchConfig{Profiles: map[int64]dispatchProfile{engineer.RoleID: profile}},
		installed: func() map[string]bool { return map[string]bool{"claude": false} },
		update:    func(int64, engineerStatus) {},
	}
	schedule := dispatchSchedule{
		workers: map[int64]dispatchWorker{engineer.ID: {profile: profile, review: true, cancel: func() { stopped.Add(1) }, done: done}},
		active:  map[int64]int64{engineer.ID: 112},
	}
	var workers sync.WaitGroup
	run.refreshWorkers(ctx, &schedule, &workers, []*kanban.Board{board})
	if stopped.Load() != 0 || schedule.active[engineer.ID] != 112 {
		t.Fatal("temporary availability probe canceled a live worker")
	}
	// Profile changes defer until completion, even without a working probe.
	profile.Model = "changed-model"
	run.config.Profiles[engineer.RoleID] = profile
	run.refreshWorkers(ctx, &schedule, &workers, []*kanban.Board{board})
	if stopped.Load() != 0 || schedule.active[engineer.ID] != 112 {
		t.Fatal("profile change interrupted the live worker")
	}
	delete(schedule.active, engineer.ID)
	run.refreshWorkers(ctx, &schedule, &workers, []*kanban.Board{board})
	if stopped.Load() != 1 || len(schedule.workers) != 0 {
		t.Fatal("the completed old worker was not removed while unavailable")
	}
}

type transientLeaseCore struct {
	dispatchCore
	detail       *kanban.CardDetail
	reads        atomic.Int32
	renewals     atomic.Int32
	readFault    atomic.Bool
	renewFault   atomic.Bool
	renewLost    atomic.Bool
	readObserved chan struct{}
}

func (c *transientLeaseCore) GetCardDetail(context.Context, int64) (*kanban.CardDetail, error) {
	c.reads.Add(1)
	select {
	case c.readObserved <- struct{}{}:
	default:
	}
	if c.readFault.Load() {
		return nil, errors.New("temporary database read failure")
	}
	return c.detail, nil
}

func (c *transientLeaseCore) ClaimCard(context.Context, kanban.Actor, int64, kanban.ClaimCardInput) (*kanban.CardDetail, error) {
	c.renewals.Add(1)
	if c.renewLost.Load() {
		return nil, kanban.ErrNotHolder
	}
	if c.renewFault.Load() {
		return nil, errors.New("temporary database renewal failure")
	}
	return c.detail, nil
}

func TestDispatchLeaseTemporaryReadFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	core := &transientLeaseCore{readObserved: make(chan struct{}, 8)}
	core.readFault.Store(true)
	run := dispatchRun{core: core, renewEvery: 5 * time.Millisecond}
	job := dispatchJob{id: 112, engineer: kanban.Engineer{ID: 391, Name: "reviewer"}, flow: dispatchFlow{review: 7}, review: true}
	stop := run.keepLease(ctx, cancel, job, new(time.Now().Add(time.Minute)))
	defer stop()
	for range 2 {
		select {
		case <-core.readObserved:
		case <-ctx.Done():
			t.Fatal("temporary database read failure canceled a live worker")
		case <-time.After(time.Second):
			t.Fatal("lease monitor stopped retrying")
		}
	}
}

func TestDispatchLeaseStopsAtLastConfirmedExpiry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	core := &transientLeaseCore{readObserved: make(chan struct{}, 8)}
	core.readFault.Store(true)
	run := dispatchRun{core: core, renewEvery: 5 * time.Millisecond}
	job := dispatchJob{id: 112, engineer: kanban.Engineer{ID: 391, Name: "reviewer"}, flow: dispatchFlow{review: 7}, review: true}
	expires := time.Now().Add(75 * time.Millisecond)
	stop := run.keepLease(ctx, cancel, job, &expires)
	defer stop()
	select {
	case <-ctx.Done():
		if time.Now().Before(expires) {
			t.Fatal("uncertain ownership stopped before confirmed expiry")
		}
	case <-time.After(time.Second):
		t.Fatal("lease monitor did not stop after confirmed expiry")
	}
	if core.reads.Load() < 2 {
		t.Fatal("lease monitor did not retry transient failures")
	}
}

func TestDispatchLeaseTemporaryRenewalFailureThenRealLoss(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	job := dispatchJob{id: 112, engineer: kanban.Engineer{ID: 391, Name: "reviewer"}, flow: dispatchFlow{review: 7}, review: true}
	expiry := time.Now().Add(time.Minute)
	core := &transientLeaseCore{
		readObserved: make(chan struct{}, 32),
		detail: &kanban.CardDetail{CardView: &kanban.CardView{
			Card:        &kanban.Card{ID: job.id, ColumnID: job.flow.review, ClaimedBy: job.engineer.Name, ClaimEngineerID: job.engineer.ID, ClaimExpiresAt: &expiry},
			ClaimActive: true,
		}},
	}
	core.renewFault.Store(true)
	run := dispatchRun{core: core, renewEvery: 5 * time.Millisecond}
	stop := run.keepLease(ctx, cancel, job, &expiry)
	defer stop()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for core.renewals.Load() < 2 {
		select {
		case <-core.readObserved:
		case <-ctx.Done():
			t.Fatal("temporary renewal failure canceled the live worker")
		case <-deadline.C:
			t.Fatal("renewal was not retried")
		}
	}
	// A successful transactional renewal check that explicitly denies ownership
	// is different from a transport/database error, and must stop promptly.
	core.renewLost.Store(true)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("confirmed lost lease did not stop promptly")
	}
	if !time.Now().Before(expiry) {
		t.Fatal("confirmed lease loss waited until expiration")
	}
}

func TestDispatchActiveWorkerStopsOnRosterRemoval(t *testing.T) {
	ctx := t.Context()
	profile := testDispatchProfile("claude")
	var stopped atomic.Bool
	done := make(chan struct{})
	close(done)
	run := dispatchRun{
		config:    dispatchConfig{Profiles: map[int64]dispatchProfile{38: profile}},
		installed: func() map[string]bool { return map[string]bool{"claude": true} },
		update:    func(int64, engineerStatus) {},
	}
	schedule := dispatchSchedule{
		workers: map[int64]dispatchWorker{391: {profile: profile, review: true, cancel: func() { stopped.Store(true) }, done: done}},
		active:  map[int64]int64{391: 112},
	}
	var workers sync.WaitGroup
	run.refreshWorkers(ctx, &schedule, &workers, nil) // project disabled/member removed
	if !stopped.Load() || len(schedule.workers) != 0 || len(schedule.active) != 0 {
		t.Fatal("explicit roster removal must stop the running worker")
	}
}
