package backend

import (
	"sync/atomic"
	"time"
)

const graphLockTTL = time.Hour

type GraphLock struct {
	deadline atomic.Int64
}

func NewGraphLock() *GraphLock {
	return &GraphLock{}
}

func (l *GraphLock) TryLock() (deadline int64, ok bool) {
	for {
		old := l.deadline.Load()
		if l.alive(old) {
			return 0, false
		}
		deadline = time.Now().Add(graphLockTTL).UnixNano()
		if l.deadline.CompareAndSwap(old, deadline) {
			return deadline, true
		}
	}
}

func (l *GraphLock) Locked() bool {
	return l.alive(l.deadline.Load())
}

func (l *GraphLock) Unlock(deadline int64) {
	l.deadline.CompareAndSwap(deadline, 0)
}

func (l *GraphLock) alive(deadline int64) bool {
	return time.Now().UnixNano() < deadline
}
