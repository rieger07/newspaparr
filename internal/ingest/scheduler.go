package ingest

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/newspaparr/newspaparr/internal/db"
)

const (
	defaultTickInterval = 30 * time.Second
	defaultConcurrency  = 4
	minDueBatchLimit    = 20
)

// Scheduler periodically polls due feeds with bounded concurrency.
type Scheduler struct {
	db           *db.DB
	fetcher      *Fetcher
	tickInterval time.Duration
	concurrency  int
	onEvent      func(eventType string, payload any)
}

// NewScheduler constructs a Scheduler. Non-positive tickInterval or concurrency use defaults.
func NewScheduler(
	database *db.DB,
	fetcher *Fetcher,
	tickInterval time.Duration,
	concurrency int,
	onEvent func(eventType string, payload any),
) *Scheduler {
	if tickInterval <= 0 {
		tickInterval = defaultTickInterval
	}
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	return &Scheduler{
		db:           database,
		fetcher:      fetcher,
		tickInterval: tickInterval,
		concurrency:  concurrency,
		onEvent:      onEvent,
	}
}

// Run polls due feeds immediately and on each ticker interval until ctx is canceled.
// It waits for in-flight polls to complete before returning.
func (s *Scheduler) Run(ctx context.Context) {
	s.pollDue(ctx)
	if ctx.Err() != nil {
		return
	}

	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pollDue(ctx)
		}
	}
}

func (s *Scheduler) pollDue(ctx context.Context) {
	limit := s.concurrency * 4
	if limit < minDueBatchLimit {
		limit = minDueBatchLimit
	}
	feeds, err := s.db.ListDueFeeds(ctx, time.Now().UTC().Unix(), limit)
	if err != nil || len(feeds) == 0 {
		return
	}

	workers := s.concurrency
	if workers > len(feeds) {
		workers = len(feeds)
	}

	jobs := make(chan db.Feed, len(feeds))
	for _, feed := range feeds {
		jobs <- feed
	}
	close(jobs)

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for feed := range jobs {
				if ctx.Err() != nil {
					return
				}
				outcome, pollErr := s.fetcher.PollFeed(ctx, feed)
				if s.onEvent != nil && !(ctx.Err() != nil && errors.Is(pollErr, context.Canceled)) {
					s.onEvent("feed.polled", outcome)
				}
			}
		}()
	}
	wg.Wait()
}
