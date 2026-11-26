package urlreview

import (
	"context"
	"log/slog"
	"time"

	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/store"
	"vsf/internal/urlrisk"
)

// Store is what the background writer needs (satisfied by *store.Store).
type Store interface {
	FindMatches(ctx context.Context, keys []normalize.Key) ([]model.Entry, error)
	EnqueueReviews(ctx context.Context, items []store.ReviewItem, ttl time.Duration) error
	PurgeReviews(ctx context.Context, maxPending int) (int64, error)
}

// Config of the queue. Zero values take the defaults.
type Config struct {
	Buffer     int           // URLs of each priority waiting in memory; beyond it new ones are dropped (default 10000)
	Batch      int           // most distinct URLs per write (default 500)
	Flush      time.Duration // one write per interval, so at most Batch/Flush URLs per second per pod (default 2s)
	TTL        time.Duration // how long a row lives (default 72h)
	MaxPending int           // most unanswered rows kept (default 100000)
	Purge      time.Duration // how often expired and excess rows are removed (default 1m)
	// SampleRate is the share (0..1) of URLs WITHOUT any signal that are queued anyway, to find what the rules miss.
	// The choice depends only on the URL, so a popular link is not more likely to be picked.
	SampleRate float64
}

func (c *Config) defaults() {
	if c.Buffer <= 0 {
		c.Buffer = 10_000
	}

	if c.Batch <= 0 {
		c.Batch = 500
	}

	if c.Flush <= 0 {
		c.Flush = 2 * time.Second
	}

	if c.TTL <= 0 {
		c.TTL = 72 * time.Hour
	}

	if c.MaxPending <= 0 {
		c.MaxPending = 100_000
	}

	if c.Purge <= 0 {
		c.Purge = time.Minute
	}
}

type candidate struct {
	url        string // canonical, NOT masked: lives only in this process's memory until the next flush
	assessment urlrisk.Assessment
}

// Queue buffers candidates and writes them in the background.
type Queue struct {
	cfg       Config
	st        Store
	log       *slog.Logger
	urgent    chan candidate // dangerous URLs: taken first, so a flood of weaker ones cannot crowd them out
	ch        chan candidate // suspicious and sampled URLs
	threshold uint64         // a signal-free URL is sampled when its hash is below this

	// Resolved once: Offer is on the check path.
	dropped func()
}

// New builds a queue; call Run to start writing.
func New(st Store, log *slog.Logger, cfg Config) *Queue {
	cfg.defaults()

	var threshold uint64
	if cfg.SampleRate > 0 {
		threshold = uint64(min(cfg.SampleRate, 1) * sampleSpace)
	}

	drop := metrics.URLReview.WithLabelValues("dropped_full")

	return &Queue{cfg: cfg, st: st, log: log, urgent: make(chan candidate, cfg.Buffer), ch: make(chan candidate, cfg.Buffer),
		threshold: threshold, dropped: drop.Inc}
}

const sampleSpace = 1_000_000

// sampleHash is FNV-1a, without allocating.
func sampleHash(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}

	return h % sampleSpace
}

// Offer implements checker.ReviewSink. It never blocks and does no I/O: a full buffer drops the URL (counted).
func (q *Queue) Offer(normalized string, a urlrisk.Assessment) {
	if a.Trusted {
		return
	}

	if a.Level == urlrisk.None && (q.threshold == 0 || sampleHash(normalized) >= q.threshold) {
		return
	}

	ch := q.ch
	if a.Level == urlrisk.Dangerous {
		ch = q.urgent
	}

	select {
	case ch <- candidate{normalized, a}:
	default:
		q.dropped()
	}
}

// Run writes one batch per Flush interval until ctx is done, then writes what is still buffered (best effort). A full
// batch stops taking URLs until it is written: the write load on the database is bounded whatever the traffic, and the
// excess waits in the buffers (and is dropped beyond them).
func (q *Queue) Run(ctx context.Context) {
	flush := time.NewTicker(q.cfg.Flush)
	defer flush.Stop()
	purge := time.NewTicker(q.cfg.Purge)
	defer purge.Stop()

	batch := newBatch()

	for {
		urgent, normal := q.urgent, q.ch
		if len(batch.order) >= q.cfg.Batch {
			urgent, normal = nil, nil
		} else if len(urgent) > 0 {
			normal = nil
		}

		select {
		case <-ctx.Done():
			q.drain(batch)

			final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			q.write(final, batch)
			cancel()

			return

		case c := <-urgent:
			batch.add(c)

		case c := <-normal:
			batch.add(c)

		case <-flush.C:
			q.write(ctx, batch)
			batch = newBatch()

		case <-purge.C:
			if _, err := q.st.PurgeReviews(ctx, q.cfg.MaxPending); err != nil && ctx.Err() == nil {
				q.log.Warn("url review purge", "err", err)
			}
		}
	}
}

// drain tops the batch up from the buffers, dangerous URLs first, without waiting.
func (q *Queue) drain(b *batch) {
	for _, ch := range []chan candidate{q.urgent, q.ch} {
		for len(ch) > 0 && len(b.order) < q.cfg.Batch {
			b.add(<-ch)
		}
	}
}

// batch collapses repeats of the same canonical URL before any work is done on them.
type batch struct {
	hits  map[string]int64
	order []candidate
}

func newBatch() *batch { return &batch{hits: map[string]int64{}} }

func (b *batch) add(c candidate) {
	if b.hits[c.url] == 0 {
		b.order = append(b.order, c)
	}

	b.hits[c.url]++
}

// write drops URLs that are already listed, masks the rest, merges the ones that became equal and stores them.
func (q *Queue) write(ctx context.Context, b *batch) {
	if len(b.order) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	items, known, err := q.prepare(ctx, b)
	if err == nil {
		err = q.st.EnqueueReviews(ctx, items, q.cfg.TTL)
	}

	if err != nil {
		metrics.URLReview.WithLabelValues("error").Add(float64(len(b.order)))
		q.log.Warn("url review write failed; batch dropped", "urls", len(b.order), "err", err)

		return
	}

	metrics.URLReview.WithLabelValues("known").Add(float64(known))
	metrics.URLReview.WithLabelValues("queued").Add(float64(len(items)))
}

// prepare turns the batch into rows. A URL that matches a blacklist entry, or a whitelist entry allowed to win for it,
// needs no review: the check path cannot know about whitelisted URLs without a database read, so it is done here.
func (q *Queue) prepare(ctx context.Context, b *batch) (items []store.ReviewItem, known int, err error) {
	keys := make([][]normalize.Key, len(b.order))

	var all []normalize.Key

	for i, c := range b.order {
		_, k, err := normalize.Candidates(normalize.TypeURL, c.url, "")
		if err != nil {
			continue // a canonical value always parses; if not, it is queued without the listed check
		}

		keys[i] = k
		all = append(all, k...)
	}

	entries, err := q.st.FindMatches(ctx, all)
	if err != nil {
		return nil, 0, err
	}

	type ident struct{ mt, value string }

	listed := make(map[ident]model.Entry, len(entries))
	for _, e := range entries {
		listed[ident{e.MatchType, e.Value}] = e
	}

	index := map[string]int{} // masked URL -> position in items

	for i, c := range b.order {
		isListed := false

		if len(listed) > 0 {
			for _, k := range keys[i] {
				e, ok := listed[ident{string(k.MatchType), k.Value}]
				if ok && (e.Status != model.StatusWhitelist || normalize.WhitelistEligible(keys[i], e.MatchType, e.Value)) {
					isListed = true
					break
				}
			}
		}

		if isListed {
			known++
			continue
		}

		m, target, mt := Mask(c.url)
		hits := b.hits[c.url]

		if j, ok := index[m]; ok { // the same link with other parameter values
			items[j].Hits += hits
			continue
		}

		index[m] = len(items)
		items = append(items, store.ReviewItem{URL: m, Target: target, MatchType: string(mt), Level: int(c.assessment.Level),
			Score: c.assessment.Score, Reasons: c.assessment.Reasons(), Hits: hits})
	}

	return items, known, nil
}
