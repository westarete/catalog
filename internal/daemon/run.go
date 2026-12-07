package daemon

import (
	"context"
	"errors"
	"slices"
	"time"

	"westarete.com/catalog/internal/journal"
	"westarete.com/catalog/internal/planner"
)

// Run keeps the catalogs current until ctx ends or tick is closed, and then
// returns nil. It takes one step at once and another on each tick: it crawls,
// then summarizes waiting files until there are none, ctx ends, the model
// service fails, or the next tick arrives. A tick that arrives during a step
// starts the next step as soon as the current file is done, so a long backlog
// doesn't hold up crawling.
//
// After the service fails, Run stops summarizing with that client for a
// while, starting at a minute and doubling each time the service fails again
// for it, but it goes on crawling, publishing listings, and summarizing with
// other clients. The pause counts from the tick that started the step, so a
// one-minute pause ends on the next tick. A new API key or model ends the
// pause at once. Run journals a pause when summarizing with a client stops
// and a resume when its model next answers, one event for each watched folder
// whose catalogs the client serves. Run doesn't stop for any other
// error: it writes the error to Log and tries again on the next tick. Run
// crawls and publishes listings for a catalog whose key isn't loaded, but
// doesn't summarize its files.
//
// Run publishes a new Snapshot when it starts, after each crawl, and after
// each file it summarizes.
func (d *Daemon) Run(ctx context.Context, clock func() time.Time, tick <-chan time.Time) error {
	at := clock()
	d.started = at
	d.logError(d.publishStatus())
	for {
		next, ticked := d.step(ctx, clock, at, tick)
		if !ticked {
			if next, ticked = nextTick(ctx, tick); !ticked {
				return nil
			}
		}
		at = next
	}
}

// nextTick waits for the next tick and returns its time. It returns false if
// ctx ends or tick is closed first.
func nextTick(ctx context.Context, tick <-chan time.Time) (time.Time, bool) {
	select {
	case <-ctx.Done():
		return time.Time{}, false
	case t, ok := <-tick:
		return t, ok
	}
}

// step crawls, then summarizes files until no file with a client that isn't
// paused is waiting. at is the time of the tick that started the step. If
// a tick arrives while step summarizes, step stops after the current file and
// returns that tick's time and true.
func (d *Daemon) step(ctx context.Context, clock func() time.Time, at time.Time, tick <-chan time.Time) (time.Time, bool) {
	d.logError(d.Crawl(clock()))
	ready := d.readyToSummarize(at)
	d.logError(d.publishStatus())
	if !ready {
		return time.Time{}, false
	}
	for ctx.Err() == nil && d.summarizeNext(ctx, clock(), at) {
		select {
		case t, ok := <-tick:
			if ok {
				return t, true
			}
			// A closed tick means no more ticks: finish the backlog, and Run
			// stops after it.
		default:
		}
	}
	return time.Time{}, false
}

// readyToSummarize reports whether a step at at may summarize: at least one
// crawled catalog has its key loaded and no paused client. It builds no
// client; summarizing builds one when a file needs it. It first ends each
// pause that has passed, so status stops showing it even if no file is
// waiting. The client's failures stay, so its backoff keeps growing if the
// service fails again, and its next success journals the resume.
func (d *Daemon) readyToSummarize(at time.Time) bool {
	for _, c := range d.clients {
		if c.paused() && !at.Before(c.pausedUntil) {
			c.pausedUntil, c.pauseReason = time.Time{}, ""
		}
	}
	return slices.ContainsFunc(d.crawled, func(dir string) bool {
		r := d.settingsFor(dir)
		if d.keys[r.KeyName] == "" {
			return false
		}
		c := d.clients[clientKeyOf(r)]
		return c == nil || !c.paused()
	})
}

// summarizeNext summarizes the next waiting file, then pauses or resumes its
// client, or logs an error, as the outcome requires, and publishes the
// status. It reports whether to go on to the next file: after a pause, the
// next file may have another client.
func (d *Daemon) summarizeNext(ctx context.Context, now, at time.Time) bool {
	defer func() { d.logError(d.publishStatus()) }()
	cl, did, err := d.work(ctx, now, false)
	var service *serviceError
	switch {
	case errors.As(err, &service):
		// A request cut short by shutdown says nothing about the service.
		if ctx.Err() != nil {
			return false
		}
		d.pause(now, at, cl, service)
		return true
	case err != nil:
		d.logError(err)
		return false
	case !did:
		return false
	}
	d.resume(now, cl)
	return true
}

// pause stops summarizing with cl, the client that failed with cause, until
// the backoff for its service problems so far has passed, counting from at,
// the tick that started the step. It journals only the first problem in a
// row, at now.
func (d *Daemon) pause(now, at time.Time, cl *client, cause error) {
	cl.failures++
	cl.pausedUntil = at.Add(planner.Backoff(cl.failures))
	cl.pauseReason = cause.Error()
	if cl.failures == 1 {
		d.journalFolders(journal.Event{Time: now, Kind: journal.KindPause, Error: cause.Error()}, cl.key)
	}
}

// resume ends cl's run of service problems, journaling it if there was one.
func (d *Daemon) resume(now time.Time, cl *client) {
	if cl.failures == 0 {
		return
	}
	cl.failures = 0
	cl.pausedUntil, cl.pauseReason = time.Time{}, ""
	d.journalFolders(journal.Event{Time: now, Kind: journal.KindResume}, cl.key)
}

// journalFolders journals e once for each watched folder whose catalogs
// the client for k serves, with Dir set to the folder.
func (d *Daemon) journalFolders(e journal.Event, k clientKey) {
	for _, folder := range d.foldersServedBy(k) {
		e.Dir = folder
		d.logError(journal.Append(d.JournalPath, e))
	}
}

func (d *Daemon) logError(err error) {
	if err != nil && d.Log != nil {
		d.Log.Print(err)
	}
}
