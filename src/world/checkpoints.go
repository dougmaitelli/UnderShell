package world

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"sshrpg/src/domain"
)

// CheckpointStore persists only fields owned by the world, not gold, identity or inventory.
type CheckpointStore interface {
	LoadCheckpoint(context.Context, int64) (domain.CharacterCheckpoint, error)
	SaveCheckpoint(context.Context, int64, domain.CharacterCheckpoint) error
}

const checkpointTimeout = 5 * time.Second

type checkpointQueue struct {
	store CheckpointStore
	mu    sync.Mutex
	chars map[int64]*characterSave
	stop  chan struct{}
	work  sync.WaitGroup
}

// A login pins the entry before loading from storage and transfers its pin to
// the live player. A dirty entry survives disconnect, including failed writes.
// All mutable fields are guarded by queue.mu; I/O never holds that lock.
type characterSave struct {
	queue     *checkpointQueue
	id        int64
	pins      int
	loaded    bool
	latest    domain.CharacterCheckpoint
	revision  uint64
	committed uint64
	attempted uint64 // revision covered by the last completed write, successful or not
	changed   chan struct{}
	lastErr   error
}

func newCheckpointQueue(store CheckpointStore) *checkpointQueue {
	return &checkpointQueue{store: store, chars: make(map[int64]*characterSave), stop: make(chan struct{})}
}

func (q *checkpointQueue) acquire(ctx context.Context, id int64) (*characterSave, error) {
	q.mu.Lock()
	select {
	case <-q.stop:
		q.mu.Unlock()
		return nil, ErrWorldClosed
	default:
	}
	e := q.chars[id]
	if e == nil {
		e = &characterSave{queue: q, id: id}
		q.chars[id] = e
	}
	e.pins++
	if e.loaded {
		q.mu.Unlock()
		return e, nil
	}
	q.work.Add(1)
	q.mu.Unlock()
	defer q.work.Done()
	ctx, cancel := context.WithTimeout(ctx, checkpointTimeout)
	defer cancel()
	state, err := q.store.LoadCheckpoint(ctx, id)
	q.mu.Lock()
	defer q.mu.Unlock()
	// A concurrent login may already have loaded and advanced this character.
	if !e.loaded {
		if err != nil {
			e.releaseLocked()
			return nil, fmt.Errorf("load character %d checkpoint: %w", id, err)
		}
		if state.Level > domain.MaxCharacterLevel {
			e.releaseLocked()
			return nil, fmt.Errorf("character %d saved level %d exceeds maximum %d", id, state.Level, domain.MaxCharacterLevel)
		}
		e.latest, e.loaded = state, true
	}
	return e, nil
}

func (e *characterSave) restore(p *Player) {
	e.queue.mu.Lock()
	state := e.latest
	e.queue.mu.Unlock()
	p.AreaID, p.X, p.Y = state.AreaID, state.X, state.Y
	p.Level, p.Experience, p.SkillPoints = state.Level, state.Experience, state.SkillPoints
	p.Attack, p.Defense, p.Vitality = state.Attack, state.Defense, state.Vitality
}

func (e *characterSave) release() {
	e.queue.mu.Lock()
	defer e.queue.mu.Unlock()
	e.releaseLocked()
}

func (e *characterSave) releaseLocked() {
	e.pins--
	if e.pins == 0 && e.committed == e.revision {
		delete(e.queue.chars, e.id)
	}
}

// record is called only by the world loop, in mutation order. While a write
// is in flight, intermediate movement is replaced with the newest checkpoint.
func (p *activePlayer) record() {
	e := p.save
	if e == nil {
		return
	}
	state := domain.CharacterCheckpoint{
		AreaID: p.AreaID, X: p.X, Y: p.Y, Level: p.Level, Experience: p.Experience,
		SkillPoints: p.SkillPoints, Attack: p.Attack, Defense: p.Defense, Vitality: p.Vitality,
	}
	e.queue.mu.Lock()
	defer e.queue.mu.Unlock()
	if e.latest == state {
		return
	}
	idle := e.revision == e.committed
	e.latest = state
	e.revision++
	if idle {
		e.queue.work.Go(e.write)
	}
}

func (e *characterSave) write() {
	q := e.queue
	finalAttempt := false
	for {
		q.mu.Lock()
		state, revision := e.latest, e.revision
		q.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
		err := q.store.SaveCheckpoint(ctx, e.id, state)
		cancel()

		q.mu.Lock()
		firstFailure := err != nil && e.lastErr == nil
		e.attempted, e.lastErr = revision, err
		if err == nil {
			e.committed = revision
		}
		if e.changed != nil {
			close(e.changed)
			e.changed = nil
		}
		if e.committed == e.revision {
			if e.pins == 0 {
				delete(q.chars, e.id)
			}
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
		if err != nil {
			if firstFailure {
				slog.Error("save character checkpoint", "character_id", e.id, "error", err)
			}
			if finalAttempt {
				return
			}
			select {
			case <-q.stop:
				finalAttempt = true
			case <-time.After(time.Second):
			}
		}
	}
}

func (q *checkpointQueue) flush(ctx context.Context, id int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	e := q.chars[id]
	if e == nil {
		return nil
	}
	for target := e.revision; e.committed < target; {
		if e.attempted >= target && e.lastErr != nil {
			return e.lastErr
		}
		if e.changed == nil {
			e.changed = make(chan struct{})
		}
		changed := e.changed
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			q.mu.Lock()
			return ctx.Err()
		case <-changed:
		}
		q.mu.Lock()
	}
	return nil
}

func (q *checkpointQueue) close() error {
	q.mu.Lock()
	close(q.stop)
	q.mu.Unlock()
	q.work.Wait()
	q.mu.Lock()
	defer q.mu.Unlock()
	var result error
	for id, e := range q.chars {
		if e.lastErr != nil {
			result = errors.Join(result, fmt.Errorf("flush character %d: %w", id, e.lastErr))
		}
	}
	return result
}
