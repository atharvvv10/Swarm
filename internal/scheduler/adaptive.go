package scheduler

import "sort"

// Adaptive is the production throughput-aware policy.
//
// Reasoning: every task has a roughly fixed communication/lease overhead
// (one-way RTT/2). For a worker with throughput T and a task of size S, the
// estimated completion time is S/T + RTT/2. Choosing small tasks minimises a
// single task's latency but maximises the fraction of time spent on overhead.
//
// Fast workers (throughput at or above the median of ready workers) therefore
// receive the largest eligible tasks, amortising overhead. Slower workers
// receive smaller tasks, producing earlier partial results and shortening
// failure recovery windows. Neither fast nor slow workers are starved because
// every pull assigns exactly one task and every worker is eligible on every
// pull. Throughput is the coordinator's EWMA of actual completed work, not a
// guess from hardwareConcurrency.
//
// Task size adaptation (splitting tiles further) is deliberately not performed
// here: deterministic task boundaries must remain stable for verification and
// reproducibility. It is listed as a later feature in LIMITATIONS.md.
type Adaptive struct{}

func NewAdaptive() *Adaptive { return &Adaptive{} }

func (a *Adaptive) Name() string { return "adaptive" }

func (a *Adaptive) Pick(s Snapshot, workerID string) (string, bool) {
	w, ok := findWorker(s, workerID)
	if !ok || w.SlotsFree < 1 {
		return "", false
	}
	tasks := eligibleTasks(s, w)
	if len(tasks) == 0 {
		return "", false
	}

	median := medianThroughput(s.Workers)
	preferLarge := w.Throughput >= median

	sort.SliceStable(tasks, func(i, j int) bool {
		if preferLarge {
			return tasks[i].Size > tasks[j].Size
		}
		return tasks[i].Size < tasks[j].Size
	})
	return tasks[0].ID, true
}

func medianThroughput(workers []WorkerView) float64 {
	if len(workers) == 0 {
		return 0
	}
	values := make([]float64, 0, len(workers))
	for _, w := range workers {
		if w.Throughput > 0 {
			values = append(values, w.Throughput)
		}
	}
	if len(values) == 0 {
		return 0
	}
	sort.Float64s(values)
	mid := len(values) / 2
	if len(values)%2 == 1 {
		return values[mid]
	}
	return (values[mid-1] + values[mid]) / 2
}

func (a *Adaptive) OnJobStart(string, []TaskView, []WorkerView) {}
func (a *Adaptive) OnJobEnd(string)                             {}
func (a *Adaptive) OnTaskReleased(string, string, string)       {}
func (a *Adaptive) OnWorkerReleased(string, string) []string    { return nil }
