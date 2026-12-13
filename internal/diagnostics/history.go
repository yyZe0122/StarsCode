package diagnostics

// ReadHistory returns the eviction floor and up to maxHistoryRead retained
// entries in ascending order. A nil after selects the newest window ending
// at through. Otherwise the window starts just after the supplied cursor.
func (l *Log) ReadHistory(after *Sequence, through Sequence) (Sequence, []Entry, error) {
	first := max(1, through-maxHistoryRead+1)
	if after != nil {
		if *after < through {
			first = *after + 1
		} else {
			through = 0 // Empty range, still read the floor without incrementing MaxInt64.
		}
	}
	if l.store != nil {
		return l.readStored(first, through)
	}

	// Copy the whole window under one ring lock so a wrap cannot mix floors.
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return 0, nil, ErrUnavailable
	}
	first, through = max(first, l.floor+1), min(through, l.head)
	if first > through {
		return l.floor, nil, nil
	}
	entries := make([]Entry, min(through-first+1, maxHistoryRead))
	for i := range entries {
		entry := l.entries[(first+Sequence(i))%liveCapacity]
		entry.Fields = entry.Fields.clone()
		entries[i] = entry
	}
	return l.floor, entries, nil
}
