package scheduler

// Static partitions tasks among the workers present when the job starts. The
// partition is deterministic and kernel-aware. Tasks that have no compatible
// worker at start time, or that belong to a worker which later disconnects, are
// kept in a shared spill list so any compatible worker can recover them.
type Static struct {
	assignment map[string][]string // jobID|workerID -> reserved task IDs
	spill      map[string][]string // jobID -> unassigned/released task IDs
}

func NewStatic() *Static {
	return &Static{
		assignment: make(map[string][]string),
		spill:      make(map[string][]string),
	}
}

func (s *Static) Name() string { return "static" }

func (s *Static) OnJobStart(jobID string, tasks []TaskView, workers []WorkerView) {
	delete(s.spill, jobID)
	for key := range s.assignment {
		if len(key) > len(jobID) && key[:len(jobID)+1] == jobID+"|" {
			delete(s.assignment, key)
		}
	}
	if len(workers) == 0 {
		ids := make([]string, 0, len(tasks))
		for _, t := range tasks {
			ids = append(ids, t.ID)
		}
		s.spill[jobID] = ids
		return
	}
	for i, task := range tasks {
		compatible := make([]string, 0, len(workers))
		for _, w := range workers {
			if taskSupported(w, task) {
				compatible = append(compatible, w.ID)
			}
		}
		if len(compatible) == 0 {
			s.spill[jobID] = append(s.spill[jobID], task.ID)
			continue
		}
		key := jobID + "|" + compatible[i%len(compatible)]
		s.assignment[key] = append(s.assignment[key], task.ID)
	}
}

func (s *Static) OnJobEnd(jobID string) {
	for key := range s.assignment {
		if len(key) > len(jobID) && key[:len(jobID)+1] == jobID+"|" {
			delete(s.assignment, key)
		}
	}
	delete(s.spill, jobID)
}

// OnTaskReleased returns one failed task to the shared spill list. It is used
// for task-level retries that are not caused by a whole worker disappearing.
func (s *Static) OnTaskReleased(jobID, taskID, _ string) {
	s.spill[jobID] = append(s.spill[jobID], taskID)
}

// OnWorkerReleased drains both in-flight and reserved-but-unassigned tasks for
// a disconnected worker. Returning the IDs lets the coordinator emit one
// reassignment event per recovered task.
func (s *Static) OnWorkerReleased(jobID, workerID string) []string {
	key := jobID + "|" + workerID
	bucket := s.assignment[key]
	if len(bucket) == 0 {
		return nil
	}
	s.spill[jobID] = append(s.spill[jobID], bucket...)
	delete(s.assignment, key)
	return append([]string(nil), bucket...)
}

func (s *Static) Pick(snap Snapshot, workerID string) (string, bool) {
	w, ok := findWorker(snap, workerID)
	if !ok || w.SlotsFree < 1 {
		return "", false
	}
	queued := make(map[string]TaskView, len(snap.Tasks))
	for _, t := range snap.Tasks {
		queued[t.ID] = t
	}
	key := snap.JobID + "|" + workerID

	// Prefer this worker's own partition. Incompatible queued entries are moved
	// to spill so a worker that changed capabilities cannot strand them.
	kept := make([]string, 0, len(s.assignment[key]))
	for i, id := range s.assignment[key] {
		task, exists := queued[id]
		if !exists {
			continue
		}
		if !taskSupported(w, task) {
			s.spill[snap.JobID] = append(s.spill[snap.JobID], id)
			continue
		}
		kept = append(kept, s.assignment[key][i+1:]...)
		s.assignment[key] = kept
		return id, true
	}
	s.assignment[key] = kept

	// Then consume the shared spill, preserving entries this worker cannot run.
	remaining := make([]string, 0, len(s.spill[snap.JobID]))
	spill := s.spill[snap.JobID]
	for i, id := range spill {
		task, exists := queued[id]
		if !exists {
			continue
		}
		if !taskSupported(w, task) {
			remaining = append(remaining, id)
			continue
		}
		remaining = append(remaining, spill[i+1:]...)
		s.spill[snap.JobID] = remaining
		return id, true
	}
	s.spill[snap.JobID] = remaining
	return "", false
}
