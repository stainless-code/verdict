package lsp

import "sync"

type jobQueue struct {
	waiting  []func()
	limit    int
	capacity int
	running  int
	mu       sync.Mutex
}

func (q *jobQueue) submit(job func()) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running < q.limit {
		q.running++
		go q.run(job)
		return true
	}
	if len(q.waiting) >= q.capacity {
		return false
	}
	q.waiting = append(q.waiting, job)
	return true
}

func (q *jobQueue) run(job func()) {
	for job != nil {
		job()
		job = q.next()
	}
}

func (q *jobQueue) next() func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waiting) == 0 {
		q.running--
		return nil
	}
	job := q.waiting[0]
	q.waiting[0] = nil
	q.waiting = q.waiting[1:]
	return job
}

func (q *jobQueue) counts() (running, waiting int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.running, len(q.waiting)
}
