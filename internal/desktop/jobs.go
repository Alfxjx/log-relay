package desktop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

const maxStoredJobs = 20

type jobRecord struct {
	snapshot JobSnapshot
	cancel   context.CancelFunc
	subs     map[chan jobEvent]struct{}
}

type jobEvent struct {
	Kind string      `json:"kind"` // line, snapshot
	Line string      `json:"line,omitempty"`
	Job  JobSnapshot `json:"job"`
}

// JobManager tracks asynchronous Dev jobs and streams their output via SSE.
type JobManager struct {
	mu    sync.Mutex
	order []string
	jobs  map[string]*jobRecord
}

// NewJobManager constructs an empty JobManager.
func NewJobManager() *JobManager {
	return &JobManager{
		jobs: make(map[string]*jobRecord),
	}
}

// Start registers a new running job and returns its ID, cancellable context, and output writer.
func (m *JobManager) Start(parent context.Context, kind, summary string) (string, context.Context, *jobWriter) {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	ctx, cancel := context.WithCancel(parent)

	rec := &jobRecord{
		snapshot: JobSnapshot{
			ID:        id,
			Kind:      kind,
			Status:    "running",
			Summary:   summary,
			Lines:     []string{},
			StartedAt: time.Now(),
		},
		cancel: cancel,
		subs:   make(map[chan jobEvent]struct{}),
	}

	m.mu.Lock()
	m.jobs[id] = rec
	m.order = append(m.order, id)
	for len(m.order) > maxStoredJobs {
		oldest := m.order[0]
		m.order = m.order[1:]
		if old, ok := m.jobs[oldest]; ok && old.snapshot.Status != "running" {
			delete(m.jobs, oldest)
		}
	}
	m.mu.Unlock()

	return id, ctx, &jobWriter{mgr: m, id: id}
}

// AppendLine records a log line and broadcasts it to subscribers.
func (m *JobManager) AppendLine(id, line string) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return
	}
	m.mu.Lock()
	rec, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	rec.snapshot.Lines = append(rec.snapshot.Lines, line)
	snap := copySnapshot(rec.snapshot)
	subs := make([]chan jobEvent, 0, len(rec.subs))
	for ch := range rec.subs {
		subs = append(subs, ch)
	}
	m.mu.Unlock()

	ev := jobEvent{Kind: "line", Line: line, Job: snap}
	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Finish marks a job as done, failed, or canceled and notifies subscribers.
func (m *JobManager) Finish(id, status, errMsg, taskID, outputDir, zipPath string) {
	m.mu.Lock()
	rec, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	rec.snapshot.Status = status
	rec.snapshot.Error = errMsg
	rec.snapshot.TaskID = taskID
	rec.snapshot.OutputDir = outputDir
	rec.snapshot.ZipPath = zipPath
	rec.snapshot.FinishedAt = time.Now()
	snap := copySnapshot(rec.snapshot)
	subs := make([]chan jobEvent, 0, len(rec.subs))
	for ch := range rec.subs {
		subs = append(subs, ch)
	}
	m.mu.Unlock()

	ev := jobEvent{Kind: "snapshot", Job: snap}
	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Cancel cancels a running job by ID.
func (m *JobManager) Cancel(id string) bool {
	m.mu.Lock()
	rec, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return false
	}
	cancel := rec.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return true
}

// List returns snapshots of recent jobs, newest first.
func (m *JobManager) List() []JobSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]JobSnapshot, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		if rec, ok := m.jobs[m.order[i]]; ok {
			out = append(out, copySnapshot(rec.snapshot))
		}
	}
	return out
}

// Get returns a snapshot for a single job ID.
func (m *JobManager) Get(id string) (JobSnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.jobs[id]
	if !ok {
		return JobSnapshot{}, false
	}
	return copySnapshot(rec.snapshot), true
}

// Subscribe registers an SSE subscriber for a job and returns initial snapshot, channel, and unsubscribe func.
func (m *JobManager) Subscribe(id string) (JobSnapshot, <-chan jobEvent, func(), bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.jobs[id]
	if !ok {
		return JobSnapshot{}, nil, nil, false
	}
	ch := make(chan jobEvent, 64)
	rec.subs[ch] = struct{}{}
	unsub := func() {
		m.mu.Lock()
		if r, exists := m.jobs[id]; exists {
			delete(r.subs, ch)
		}
		m.mu.Unlock()
	}
	return copySnapshot(rec.snapshot), ch, unsub, true
}

func copySnapshot(s JobSnapshot) JobSnapshot {
	cp := s
	cp.Lines = append([]string(nil), s.Lines...)
	return cp
}

type jobWriter struct {
	mgr *JobManager
	id  string
	mu  sync.Mutex
	buf string
}

func (w *jobWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf += string(p)
	for {
		idx := strings.IndexByte(w.buf, '\n')
		if idx < 0 {
			break
		}
		line := w.buf[:idx]
		w.buf = w.buf[idx+1:]
		w.mgr.AppendLine(w.id, line)
	}
	return len(p), nil
}

func (w *jobWriter) Flush() {
	w.mu.Lock()
	rem := strings.TrimSpace(w.buf)
	w.buf = ""
	w.mu.Unlock()
	if rem != "" {
		w.mgr.AppendLine(w.id, rem)
	}
}
