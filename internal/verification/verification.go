// Package verification applies workload-specific result checks. A checksum is
// only an integrity check; sampled recomputation is what tests correctness.
// Sampled verification cannot guarantee correctness against arbitrary malicious
// participants; see SECURITY.md and LIMITATIONS.md.
package verification

import (
	"errors"
	"fmt"
	"time"

	"github.com/swarm-project/swarm/internal/workloads"
)

type Mode string

const (
	Structural Mode = "structural"
	Sampled    Mode = "sampled"
	Full       Mode = "full"
)

type Result struct {
	OK         bool    `json:"ok"`
	Mode       Mode    `json:"mode"`
	Units      int     `json:"units"`
	Mismatches int     `json:"mismatches"`
	DurationMs float64 `json:"durationMs"`
	Detail     string  `json:"detail,omitempty"`
}

type Verifier struct {
	Mode Mode
}

func ParseMode(s string) (Mode, error) {
	switch s {
	case "", "structural":
		return Structural, nil
	case "sampled":
		return Sampled, nil
	case "full":
		return Full, nil
	default:
		return "", fmt.Errorf("unknown verification mode %q", s)
	}
}

func (v Verifier) Verify(w workloads.Workload, spec workloads.TaskSpec, data []byte) (Result, error) {
	start := time.Now()
	if err := w.ValidateResult(spec, data); err != nil {
		return Result{Mode: v.Mode, Detail: err.Error(), DurationMs: ms(start)}, err
	}
	if v.Mode == Structural {
		return Result{OK: true, Mode: v.Mode, DurationMs: ms(start)}, nil
	}

	samples := 24
	if v.Mode == Full {
		// Bound full verification so a hostile task size cannot stall the
		// coordinator. For Monte Carlo this still recomputes every sample in
		// the task because its result is a single count.
		samples = int(spec.Size)
		if samples > 65536 {
			samples = 65536
		}
	}
	checked, mismatches, err := w.VerifySampled(spec, data, samples)
	res := Result{
		OK:   err == nil && mismatches == 0,
		Mode: v.Mode, Units: checked, Mismatches: mismatches,
		DurationMs: ms(start),
	}
	if err != nil {
		res.Detail = err.Error()
		return res, err
	}
	if mismatches > 0 {
		res.Detail = fmt.Sprintf("%d/%d reference samples differed", mismatches, checked)
		return res, errors.New(res.Detail)
	}
	return res, nil
}

func ms(start time.Time) float64 {
	return float64(time.Since(start).Microseconds()) / 1000.0
}
