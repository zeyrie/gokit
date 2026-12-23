package ratelimit

// TrackedKeys lets tests observe how many keys are held in memory.
func (l *Limiter) TrackedKeys() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}
