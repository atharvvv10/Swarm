package scheduler

// Pull is the production baseline: workers request work when they have free
// slots. Fast workers naturally finish more tasks and therefore request more,
// without the coordinator predicting speed. It implements genuine pull-based
// distribution, not simulated progress.
type Pull struct{}

func NewPull() *Pull { return &Pull{} }

func (p *Pull) Name() string { return "pull" }

func (p *Pull) Pick(s Snapshot, workerID string) (string, bool) {
	w, ok := findWorker(s, workerID)
	if !ok {
		return "", false
	}
	tasks := eligibleTasks(s, w)
	if len(tasks) == 0 {
		return "", false
	}
	// Stable creation order keeps task boundaries deterministic.
	best := tasks[0]
	for _, t := range tasks[1:] {
		if t.Seq < best.Seq {
			best = t
		}
	}
	return best.ID, true
}

func (p *Pull) OnJobStart(string, []TaskView, []WorkerView) {}
func (p *Pull) OnJobEnd(string)                             {}
func (p *Pull) OnTaskReleased(string, string, string)       {}
func (p *Pull) OnWorkerReleased(string, string) []string    { return nil }
