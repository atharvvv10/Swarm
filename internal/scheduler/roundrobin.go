package scheduler

// RoundRobin rotates through queued tasks while respecting each worker's free
// slots. It is a second simple baseline for scheduler comparisons.
type RoundRobin struct {
	cursor map[string]int
}

func NewRoundRobin() *RoundRobin { return &RoundRobin{cursor: make(map[string]int)} }

func (r *RoundRobin) Name() string { return "roundrobin" }

func (r *RoundRobin) Pick(s Snapshot, workerID string) (string, bool) {
	w, ok := findWorker(s, workerID)
	if !ok || w.SlotsFree < 1 {
		return "", false
	}
	tasks := eligibleTasks(s, w)
	if len(tasks) == 0 {
		return "", false
	}
	sortTasksBySeq(tasks)
	start := r.cursor[s.JobID] % len(tasks)
	for i := 0; i < len(tasks); i++ {
		candidate := tasks[(start+i)%len(tasks)]
		r.cursor[s.JobID] = ((start + i) + 1) % len(tasks)
		return candidate.ID, true
	}
	return "", false
}

func sortTasksBySeq(t []TaskView) {
	for i := 1; i < len(t); i++ {
		for j := i; j > 0 && t[j].Seq < t[j-1].Seq; j-- {
			t[j], t[j-1] = t[j-1], t[j]
		}
	}
}

func (r *RoundRobin) OnJobStart(jobID string, _ []TaskView, _ []WorkerView) {
	delete(r.cursor, jobID)
}
func (r *RoundRobin) OnJobEnd(jobID string)                    { delete(r.cursor, jobID) }
func (r *RoundRobin) OnTaskReleased(string, string, string)    {}
func (r *RoundRobin) OnWorkerReleased(string, string) []string { return nil }
