package evalreport

import "strings"

type Comparison struct {
	Mode             string             `json:"mode"`
	Comparable       bool               `json:"comparable"`
	ChangedVariables []string           `json:"changed_variables"`
	Reasons          []string           `json:"reasons"`
	Regressions      []string           `json:"regressions"`
	Deltas           map[string]float64 `json:"deltas"`
}

func NewComparison(ablation bool) Comparison {
	mode := "regression"
	if ablation {
		mode = "single_variable_ablation"
	}
	return Comparison{Mode: mode, Comparable: true, ChangedVariables: []string{},
		Reasons: []string{}, Regressions: []string{}, Deltas: map[string]float64{}}
}

func (c *Comparison) Require(match bool, reason string) {
	if !match {
		c.Comparable = false
		c.Reasons = append(c.Reasons, reason)
	}
}

func (c *Comparison) RegressIf(regressed bool, reason string) {
	if regressed {
		c.Regressions = append(c.Regressions, reason)
	}
}

// A baseline can block a passing dataset, never override a failed sample.
func (c Comparison) ApplyTo(gate *Gate) {
	if !c.Comparable {
		gate.Passed = false
		gate.Reasons = append(gate.Reasons, "baseline is not comparable: "+strings.Join(c.Reasons, ", "))
	} else if len(c.Regressions) > 0 {
		gate.Passed = false
		gate.Reasons = append(gate.Reasons, c.Regressions...)
	}
}
